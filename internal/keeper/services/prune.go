package services

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/procid"
)

// StampFile holds the deploy time (unix nanoseconds) inside a release; it
// orders releases for pruning.
const StampFile = ".deployed"

// RetiredFile holds the time (unix nanoseconds) a release was first seen not
// current; MinRetain counts from it (D-574).
const RetiredFile = ".retired"

// MinRetain is how long a release is kept after it stopped being current,
// whatever the retention count (D-574): processes started from it (window
// helpers, a keeper before its re-exec) keep reading their program file, and
// macOS stops giving them the external volume once it is deleted.
const MinRetain = 24 * time.Hour

// ReadTrim is the content of file p without surrounding space, "" when p
// cannot be read.
func ReadTrim(p string) string {
	b, _ := os.ReadFile(p)
	return strings.TrimSpace(string(b))
}

// PruneReleases keeps the newest s.Keep releases plus current and the previous
// good one, and every release that stopped being current less than MinRetain
// ago (D-574), and deletes the rest, except a release that holds the executable of
// a live process (D-548): that one is kept, logged with the pid, and falls to a
// later pass once nothing runs from it. When the processes cannot be listed
// nothing is deleted and one line says why. logf is told.
func PruneReleases(s *Service, now time.Time, logf func(string, ...any)) {
	pruneReleases(s, now, procid.Executables, logf)
}

// pruneReleases is PruneReleases with the process lister given.
func pruneReleases(s *Service, now time.Time, procs func() ([]procid.Proc, error), logf func(string, ...any)) {
	rel := filepath.Join(s.Dir, "releases")
	ents, err := os.ReadDir(rel)
	if err != nil {
		return
	}
	type v struct {
		sha   string
		stamp int64
	}
	var vs []v
	for _, e := range ents {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		var n int64
		_, _ = fmt.Sscan(ReadTrim(filepath.Join(rel, e.Name(), StampFile)), &n)
		vs = append(vs, v{e.Name(), n})
	}
	cur := CurrentSHA(s)
	young := map[string]bool{}
	for _, x := range vs {
		mark := filepath.Join(rel, x.sha, RetiredFile)
		var at int64
		_, _ = fmt.Sscan(ReadTrim(mark), &at)
		switch {
		case x.sha == cur:
			_ = os.Remove(mark) // current again after a rollback: the day starts when it stops being current
		case at == 0:
			at = now.UnixNano()
			_ = os.WriteFile(mark, []byte(fmt.Sprint(at)), 0o644)
			fallthrough
		default:
			young[x.sha] = now.Sub(time.Unix(0, at)) < MinRetain
		}
	}
	slices.SortFunc(vs, func(a, b v) int { return cmp.Or(cmp.Compare(b.stamp, a.stamp), cmp.Compare(b.sha, a.sha)) }) // newest first
	keep := map[string]bool{cur: true, ReadTrim(filepath.Join(s.Dir, "run", "prev_good")): true,
		ReadTrim(filepath.Join(s.Dir, "run", "good")): true}
	for _, x := range vs[:max(0, min(s.Keep, len(vs)))] {
		keep[x.sha] = true
	}
	var doomed []string
	for _, x := range vs {
		if !keep[x.sha] && !young[x.sha] {
			doomed = append(doomed, x.sha)
		}
	}
	if len(doomed) == 0 {
		return
	}
	ps, err := procs()
	if err != nil {
		logf("keeper: service %s: no release pruned, cannot tell which are in use: %v", s.Name, err)
		return
	}
	for _, sha := range doomed {
		if pid := holder(filepath.Join(rel, sha), ps); pid != 0 {
			logf("keeper: service %s: release %s kept, pid %d still runs from it", s.Name, sha, pid)
			continue
		}
		_ = os.RemoveAll(filepath.Join(rel, sha))
	}
}

// HeldBy is the pid of a live process whose executable lies inside dir, 0
// when none does; the error says the processes could not be listed.
func HeldBy(dir string) (int, error) {
	ps, err := procid.Executables()
	if err != nil {
		return 0, err
	}
	return holder(dir, ps), nil
}

// holder is the pid of a process in ps whose executable lies inside dir, 0
// when none does. Symlinks in dir are resolved like those of the executables.
func holder(dir string, ps []procid.Proc) int {
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		dir = r
	}
	for _, p := range ps {
		exe := p.Exe
		if r, err := filepath.EvalSymlinks(exe); err == nil {
			exe = r
		}
		if strings.HasPrefix(exe, dir+string(filepath.Separator)) {
			return p.Pid
		}
	}
	return 0
}
