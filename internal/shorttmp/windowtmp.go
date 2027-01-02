package shorttmp

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// Cleaning inside the TMPDIR of each registered window (D-736). The directory
// itself stays; its top-level entries are judged one by one, as a whole tree,
// and whatever cannot be judged is kept. No link is followed, nothing on
// another device is touched, and no program is run over what a window wrote.

// windowKeep is how long an entry stays after its last read or write: as long
// as a worktree with uncommitted changes (D-734).
const windowKeep = 72 * time.Hour

// reCacheName names the top-level directories that a tool builds again by
// itself; a directory holding CACHEDIR.TAG says the same of itself.
var reCacheName = regexp.MustCompile(`^(node-compile-cache|v8-compile-cache.*|jiti|tsx-[0-9]+|go-build[0-9]+)$`)

// WindowTmp is one pass over the temporary directories of the windows.
type WindowTmp struct {
	Root, Home string
	Apply      bool // false: only record what would go
	Pressed    bool // under LowFree: rebuildable caches go after pressureIdle
	Now        time.Time
	// Open lists the inodes some process holds, as a file or as its working
	// directory; nil asks lsof.
	Open func() (map[uint64]bool, error)
	// Changed is a file's change time; nil reads it (tests cannot date it).
	Changed func(path string) time.Time
}

// WindowItem is an entry a pass removed, or would remove.
type WindowItem struct {
	Name  string        `json:"name"`
	Bytes int64         `json:"bytes"`
	Idle  time.Duration `json:"idle"`
	Cache bool          `json:"cache,omitempty"`
}

// WindowUse is one window's directory in a pass: Bytes is what it held when the
// pass began.
type WindowUse struct {
	ID    string       `json:"id"`
	Bytes int64        `json:"bytes"`
	Items []WindowItem `json:"items,omitempty"`
}

// WindowTmpReport is the record of a pass.
type WindowTmpReport struct {
	At      time.Time   `json:"at"`
	Apply   bool        `json:"apply"`
	Windows []WindowUse `json:"windows"`
	Error   string      `json:"error,omitempty"`
}

// scanned is what one walk of a top-level entry saw.
type scanned struct {
	newest      time.Time
	bytes       int64
	inodes      []uint64
	git, unsure bool
}

// scan walks the tree at p without following links. A read updates only the
// access time of a file; a directory's is changed by this walk itself.
func (w WindowTmp) scan(p string, dev uint64) (s scanned) {
	err := filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		var st unix.Stat_t
		if err := unix.Lstat(q, &st); err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if uint64(st.Dev) != dev { // a mount point
			return errors.New("another device")
		}
		s.git = s.git || d.Name() == ".git"
		s.inodes = append(s.inodes, uint64(st.Ino))
		times := []time.Time{fi.ModTime(), time.Unix(st.Ctim.Unix())}
		if w.Changed != nil {
			times[1] = w.Changed(q)
		}
		if d.Type().IsRegular() {
			times = append(times, time.Unix(st.Atim.Unix()))
		}
		for _, t := range times {
			if t.After(s.newest) {
				s.newest = t
			}
		}
		if !d.IsDir() {
			s.bytes += allocatedBytes(fi)
		}
		return nil
	})
	s.unsure = err != nil
	return s
}

// Run does the pass.
func (w WindowTmp) Run() WindowTmpReport {
	rep := WindowTmpReport{At: w.Now, Apply: w.Apply}
	var root unix.Stat_t
	if err := unix.Stat(w.Root, &root); err != nil {
		rep.Error = err.Error()
		return rep
	}
	open := w.Open
	if open == nil {
		open = openInodes
	}
	// Asked once, and only when something is old enough to go. When what is in
	// use is unknown, nothing goes.
	held := sync.OnceValue(func() map[uint64]bool {
		inodes, err := open()
		if err != nil {
			rep.Error = "list open files: " + err.Error()
			return nil
		}
		return inodes
	})
	ids, _ := os.ReadDir(filepath.Join(w.Home, "windows"))
	for _, id := range ids {
		dir := filepath.Join(w.Root, WindowName(w.Home, id.Name()))
		var st unix.Stat_t
		// Only a real directory of ours on the root's device.
		if !id.IsDir() || unix.Lstat(dir, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Dev != root.Dev || int(st.Uid) != os.Getuid() {
			continue
		}
		rep.Windows = append(rep.Windows, w.window(id.Name(), dir, uint64(root.Dev), held, &rep))
	}
	return rep
}

// window judges the entries of one window's directory, caches first.
func (w WindowTmp) window(id, dir string, dev uint64, held func() map[uint64]bool, rep *WindowTmpReport) WindowUse {
	use := WindowUse{ID: id}
	var due []WindowItem
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		s := w.scan(p, dev)
		use.Bytes += s.bytes
		_, tag := os.Lstat(filepath.Join(p, "CACHEDIR.TAG"))
		it := WindowItem{Name: e.Name(), Bytes: s.bytes, Idle: w.Now.Sub(s.newest), Cache: e.IsDir() && (reCacheName.MatchString(e.Name()) || tag == nil)}
		old := it.Idle >= windowKeep || (w.Pressed && it.Cache && it.Idle >= pressureIdle)
		if !old || s.unsure || s.git {
			continue
		}
		if in := held(); in == nil || slices.ContainsFunc(s.inodes, func(n uint64) bool { return in[n] }) {
			continue
		}
		due = append(due, it)
	}
	slices.SortStableFunc(due, func(a, b WindowItem) int {
		switch {
		case a.Cache == b.Cache:
			return 0
		case a.Cache:
			return -1
		}
		return 1
	})
	for _, it := range due {
		if w.Apply {
			p := filepath.Join(dir, it.Name)
			// Look again: something may have been written since the first walk.
			if s := w.scan(p, dev); s.unsure || s.git || s.newest.After(w.Now.Add(-it.Idle)) {
				continue
			}
			if err := RemoveAll(p); err != nil {
				rep.Error = err.Error()
				continue
			}
		}
		use.Items = append(use.Items, it)
	}
	return use
}

// openInodes asks lsof for the inodes this user's processes hold. Inodes, not
// paths: lsof escapes names, and one file has several paths.
func openInodes() (map[uint64]bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute) // real-clock: bounds an external program
	defer cancel()
	bin, err := exec.LookPath("lsof")
	if err != nil {
		bin = "/usr/sbin/lsof" // not in every daemon's PATH
	}
	out, err := exec.CommandContext(ctx, bin, "-w", "-n", "-P", "-u", strconv.Itoa(os.Getuid()), "-F", "i").Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", bin, err)
	}
	held := map[uint64]bool{}
	for _, line := range bytes.Split(out, []byte("\n")) {
		if num, ok := strings.CutPrefix(string(line), "i"); ok {
			if n, err := strconv.ParseUint(num, 10, 64); err == nil {
				held[n] = true
			}
		}
	}
	if len(held) == 0 { // this process alone holds its working directory
		return nil, fmt.Errorf("%s listed nothing", bin)
	}
	return held, nil
}

// windowTmpLogged bounds the lines a report-only pass logs per window; the
// record under Home holds every entry.
const windowTmpLogged = 20

// bySize is the items, largest first.
func bySize(items []WindowItem) []WindowItem {
	return slices.SortedStableFunc(slices.Values(items), func(a, b WindowItem) int { return cmp.Compare(b.Bytes, a.Bytes) })
}

// windowTmpEvery is how often a pass is due with room to spare.
const windowTmpEvery = time.Hour

func windowTmpRecord(home string) string { return filepath.Join(home, "run", "window-tmp.json") }

func loadWindowTmp(home string) (r WindowTmpReport, ok bool) {
	data, err := os.ReadFile(windowTmpRecord(home))
	return r, err == nil && json.Unmarshal(data, &r) == nil
}

// Due runs the pass an hour after the last recorded one, and at once when the
// disk is short; it records the result under Home and returns the lines for the
// daemon's log. now is the scheduler's clock, which dates the record; w.Now may
// be held back to the file system's time.
func (w WindowTmp) Due(now time.Time) []string {
	if last, ok := loadWindowTmp(w.Home); ok && !w.Pressed && now.Sub(last.At) < windowTmpEvery {
		return nil
	}
	rep := w.Run()
	rep.At = now
	verb := "would remove"
	if rep.Apply {
		verb = "removed"
	}
	var lines []string
	for _, u := range rep.Windows {
		items := bySize(u.Items)
		if !rep.Apply {
			items = items[:min(windowTmpLogged, len(items))]
		}
		for _, it := range items {
			lines = append(lines, fmt.Sprintf("window tmp %s: %s %s (%d MiB, idle %dh)", u.ID, verb, quoteName(it.Name), it.Bytes>>20, int(it.Idle.Hours())))
		}
		if n := len(u.Items) - len(items); n > 0 {
			lines = append(lines, fmt.Sprintf("window tmp %s: and %d more, all listed in %s", u.ID, n, windowTmpRecord(w.Home)))
		}
	}
	if rep.Error != "" {
		lines = append(lines, "window tmp: "+rep.Error)
	}
	data, err := json.Marshal(rep)
	if err == nil {
		if err = os.MkdirAll(filepath.Dir(windowTmpRecord(w.Home)), 0o700); err == nil {
			err = os.WriteFile(windowTmpRecord(w.Home), data, 0o600)
		}
	}
	if err != nil {
		lines = append(lines, "window tmp record: "+err.Error())
	}
	return lines
}

// quoteName keeps a name a session chose on its own line.
func quoteName(s string) string {
	q := strconv.QuoteToGraphic(s)
	return q[1 : len(q)-1]
}

// WindowTmpStatus words the last pass for foreman status; "" before the first.
func WindowTmpStatus(home string, loc *time.Location) string {
	rep, ok := loadWindowTmp(home)
	if !ok || len(rep.Windows) == 0 && rep.Error == "" {
		return ""
	}
	mode, did := "仅记录，未删除", "本来会删"
	if rep.Apply {
		mode, did = "已删除", "删了"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "需求窗口临时目录（%s 清理，%s）：\n", rep.At.In(loc).Format("01-02 15:04"), mode)
	for _, u := range rep.Windows {
		var freed int64
		names := make([]string, 0, len(u.Items))
		for _, it := range bySize(u.Items) {
			freed += it.Bytes
			names = append(names, fmt.Sprintf("%s（%d MiB，%d 小时未动）", quoteName(it.Name), it.Bytes>>20, int(it.Idle.Hours())))
		}
		fmt.Fprintf(&b, "  %s：占用 %d MiB；%s %d 项，%d MiB", u.ID, u.Bytes>>20, did, len(u.Items), freed>>20)
		if len(names) > 0 {
			b.WriteString("：" + strings.Join(names[:min(3, len(names))], "、"))
		}
		b.WriteString("\n")
	}
	if rep.Error != "" {
		fmt.Fprintf(&b, "  出错：%s\n", rep.Error)
	}
	return b.String()
}
