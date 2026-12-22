package history

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// staleKey prefixes the once-per-occurrence keys of programs that run a
// replaced or deleted file (D-574).
const staleKey = "stale-exe:"

// staleConds adds one notice per program that has processes running a replaced
// or deleted file. The occurrence is the set of file times (or "gone"), so the
// owner hears of each upgrade once, not once per process or per foremand restart.
func (w *Watcher) staleConds(holds map[string]bool, out *[]cond) {
	if w.Stale == nil {
		return
	}
	// Only herdr: foreman never restarts it, it holds the owner's windows.
	for _, name := range []string{"herdr"} {
		key := staleKey + name
		ps, err := w.Stale(name)
		if err != nil {
			holds[key] = true // unknown, not cleared
			continue
		}
		if len(ps) == 0 {
			continue
		}
		var pids []string
		forms := map[string]bool{}
		gone := true
		for _, p := range ps {
			pids = append(pids, fmt.Sprint(p.Pid))
			if p.Gone {
				forms["gone"] = true
			} else {
				gone = false
				forms[p.Exe+"@"+p.ModTime.UTC().Format(time.RFC3339)] = true
			}
		}
		occ := make([]string, 0, len(forms))
		for f := range forms {
			occ = append(occ, f)
		}
		sort.Strings(occ)
		sort.Strings(pids)
		what := "被替换（升级后的新版本已在磁盘上）"
		if gone {
			what = "已被删除"
		}
		holds[key] = true
		*out = append(*out, cond{key: key, occurrence: strings.Join(occ, ","),
			text: fmt.Sprintf("%s 的程序文件%s，进程 %s 仍在运行旧版本；要用新版本请自行重启 %s，foreman 不会自动重启它（会断开你的窗口）", name, what, strings.Join(pids, "、"), name)})
	}
}

// loadStale restores the occurrences already told from StaleFile.
func (w *Watcher) loadStale() {
	b, err := os.ReadFile(w.StaleFile)
	if w.StaleFile == "" || err != nil {
		return
	}
	var m map[string]string
	if json.Unmarshal(b, &m) == nil {
		for k, v := range m {
			w.occurred[k] = v
		}
		w.seen = string(b)
	}
}

// saveStale writes the stale-exe occurrences when they changed.
func (w *Watcher) saveStale() error {
	if w.StaleFile == "" {
		return nil
	}
	m := map[string]string{}
	for k, v := range w.occurred {
		if strings.HasPrefix(k, staleKey) {
			m[k] = v
		}
	}
	b, _ := json.Marshal(m)
	if string(b) == w.seen || (len(m) == 0 && w.seen == "") {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(w.StaleFile), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(w.StaleFile, b, 0o644); err != nil {
		return err
	}
	w.seen = string(b)
	return nil
}
