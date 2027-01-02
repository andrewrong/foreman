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
	OnVolume   bool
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

// volumeRoot names, in a report, what lies at the root of the volume.
const volumeRoot = "root"

// WindowItem is an entry, or a dependency directory inside one, that a pass
// removed or would remove. Short: only when space is short.
type WindowItem struct {
	Short bool          `json:"short,omitempty"`
	Name  string        `json:"name"`
	Bytes int64         `json:"bytes"`
	Idle  time.Duration `json:"idle"`
	Cache bool          `json:"cache,omitempty"`
	// ownGit: a repository inside belongs to it (a uv cache's checkouts).
	ownGit bool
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
	Pressed bool        `json:"pressed,omitempty"`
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
		// An empty .git file is a tool's marker (uv leaves them), no repository.
		s.git = s.git || d.Name() == ".git" && !(d.Type().IsRegular() && st.Size == 0)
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
			// A file linked from several places frees its space with the last.
			s.bytes += allocatedBytes(fi) / max(int64(st.Nlink), 1)
		}
		return nil
	})
	s.unsure = err != nil
	return s
}

// Run does the pass.
func (w WindowTmp) Run() WindowTmpReport {
	rep := WindowTmpReport{At: w.Now, Apply: w.Apply, Pressed: w.Pressed}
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
	if use, ok := w.pnpmStore(uint64(root.Dev), held); ok {
		w.remove(w.Root, &use, uint64(root.Dev), &rep)
		rep.Windows = append(rep.Windows, use)
	}
	ids, _ := os.ReadDir(filepath.Join(w.Home, "windows"))
	for _, id := range ids {
		dir := filepath.Join(w.Root, WindowName(w.Home, id.Name()))
		if !id.IsDir() || !ownDir(dir, uint64(root.Dev)) {
			continue
		}
		rep.Windows = append(rep.Windows, w.window(id.Name(), dir, uint64(root.Dev), held, &rep))
	}
	return rep
}

// ownDir reports a real directory (no link) of this user on device dev.
func ownDir(p string, dev uint64) bool {
	var st unix.Stat_t
	return unix.Lstat(p, &st) == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR && uint64(st.Dev) == dev && int(st.Uid) == os.Getuid()
}

// unheld reports that no process holds anything the scan saw; not knowing is
// holding.
func unheld(s scanned, held func() map[uint64]bool) bool {
	in := held()
	return in != nil && !slices.ContainsFunc(s.inodes, func(n uint64) bool { return in[n] })
}

// window judges the entries of one window's directory, caches first. An entry
// that stays may still hold dependency directories that can go.
func (w WindowTmp) window(id, dir string, dev uint64, held func() map[uint64]bool, rep *WindowTmpReport) WindowUse {
	use := WindowUse{ID: id}
	tracked := &gitIndex{files: map[string][]string{}}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		s := w.scan(p, dev)
		use.Bytes += s.bytes
		_, tag := os.Lstat(filepath.Join(p, "CACHEDIR.TAG"))
		it := WindowItem{Name: e.Name(), Bytes: s.bytes, Idle: w.Now.Sub(s.newest), Cache: e.IsDir() && (reCacheName.MatchString(e.Name()) || tag == nil)}
		it.Short = it.Idle < windowKeep
		old := !it.Short || (it.Cache && it.Idle >= pressureIdle)
		switch {
		case old && !s.unsure && !s.git && unheld(s, held):
			use.Items = append(use.Items, it)
		case e.IsDir():
			use.Items = append(use.Items, w.dependencies(dir, p, dev, held, tracked)...)
		}
	}
	slices.SortStableFunc(use.Items, func(a, b WindowItem) int {
		switch {
		case a.Cache == b.Cache:
			return 0
		case a.Cache:
			return -1
		}
		return 1
	})
	w.remove(dir, &use, dev, rep)
	return use
}

// remove deletes the items of use that are due now, and drops the ones it could
// not delete. A report-only pass deletes nothing.
func (w WindowTmp) remove(dir string, use *WindowUse, dev uint64, rep *WindowTmpReport) {
	if !w.Apply {
		return
	}
	use.Items = slices.DeleteFunc(use.Items, func(it WindowItem) bool {
		if it.Short && !w.Pressed {
			return false
		}
		p := filepath.Join(dir, it.Name)
		// Look again: something may have been written since the first walk.
		if s := w.scan(p, dev); s.unsure || (s.git && !it.ownGit) || s.newest.After(w.Now.Add(-it.Idle)) {
			return true
		}
		if err := RemoveAll(p); err != nil {
			rep.Error = err.Error()
			return true
		}
		return false
	})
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

type tally struct {
	n     int
	bytes int64
}

// split counts what goes any time and what only when space is short.
func split(items []WindowItem) (any, short tally) {
	for _, it := range items {
		t := &any
		if it.Short {
			t = &short
		}
		t.n, t.bytes = t.n+1, t.bytes+it.Bytes
	}
	return any, short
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
	var lines []string
	for _, u := range rep.Windows {
		items := bySize(u.Items)
		if rep.Apply { // what only waits for a short disk was not removed
			items = slices.DeleteFunc(items, func(it WindowItem) bool { return it.Short && !rep.Pressed })
		}
		all := len(items)
		if !rep.Apply {
			items = items[:min(windowTmpLogged, all)]
		}
		for _, it := range items {
			verb, when := "would remove", ""
			if rep.Apply {
				verb = "removed"
			}
			if it.Short {
				when = " when short of space"
			}
			lines = append(lines, fmt.Sprintf("window tmp %s: %s %s (%d MiB, idle %dh)%s", u.ID, verb, quoteName(it.Name), it.Bytes>>20, int(it.Idle.Hours()), when))
		}
		if n := all - len(items); n > 0 {
			lines = append(lines, fmt.Sprintf("window tmp %s: and %d more, all listed in %s", u.ID, n, windowTmpRecord(w.Home)))
		}
		if !rep.Apply && len(u.Items) > 0 {
			any, short := split(u.Items)
			lines = append(lines, fmt.Sprintf("window tmp %s: would remove any time %d entries (%d MiB), only when short of space %d more (%d MiB)", u.ID, any.n, any.bytes>>20, short.n, short.bytes>>20))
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
	mode, anyTime, short := "仅记录，未删除", "平时会删", "紧张时另删"
	if rep.Apply {
		mode, anyTime = "已删除", "平时删了"
		if rep.Pressed {
			short = "紧张时另删了"
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "需求窗口临时目录（%s 清理，%s）：\n", rep.At.In(loc).Format("01-02 15:04"), mode)
	for _, u := range rep.Windows {
		id := u.ID
		if id == volumeRoot {
			id = "卷根"
		}
		names := make([]string, 0, len(u.Items))
		for _, it := range bySize(u.Items) {
			names = append(names, fmt.Sprintf("%s（%d MiB，%d 小时未动）", quoteName(it.Name), it.Bytes>>20, int(it.Idle.Hours())))
		}
		a, s := split(u.Items)
		fmt.Fprintf(&b, "  %s：占用 %d MiB；%s %d 项（%d MiB），%s %d 项（%d MiB）", id, u.Bytes>>20, anyTime, a.n, a.bytes>>20, short, s.n, s.bytes>>20)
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
