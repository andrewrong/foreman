package services

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/procid"
)

// StampFile holds the deploy time (unix nanoseconds) inside a release; it
// orders releases for pruning.
const StampFile = ".deployed"

// Proc is a live process with the real path of its executable.
type Proc = procid.Proc

// LiveProcs lists the live processes of this user (procid.Executables).
func LiveProcs() ([]Proc, error) { return procid.Executables() }

func readTrim(p string) string {
	b, _ := os.ReadFile(p)
	return strings.TrimSpace(string(b))
}

// PruneReleases keeps the newest s.Keep releases plus current and the previous
// good one, and deletes the rest, except a release that holds the executable of
// a live process (D-548): that one is kept, logged with the pid, and falls to a
// later pass once nothing runs from it. When the processes cannot be listed
// nothing is deleted and one line says why. procs lists them; logf is told.
func PruneReleases(s *Service, procs func() ([]procid.Proc, error), logf func(string, ...any)) {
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
		_, _ = fmt.Sscan(readTrim(filepath.Join(rel, e.Name(), StampFile)), &n)
		vs = append(vs, v{e.Name(), n})
	}
	slices.SortFunc(vs, func(a, b v) int { return cmp.Or(cmp.Compare(b.stamp, a.stamp), cmp.Compare(b.sha, a.sha)) }) // newest first
	keep := map[string]bool{CurrentSHA(s): true, readTrim(filepath.Join(s.Dir, "run", "prev_good")): true,
		readTrim(filepath.Join(s.Dir, "run", "good")): true}
	for _, x := range vs[:max(0, min(s.Keep, len(vs)))] {
		keep[x.sha] = true
	}
	var doomed []string
	for _, x := range vs {
		if !keep[x.sha] {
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
		if pid := Holder(filepath.Join(rel, sha), ps); pid != 0 {
			logf("keeper: service %s: release %s kept, pid %d still runs from it", s.Name, sha, pid)
			continue
		}
		_ = os.RemoveAll(filepath.Join(rel, sha))
	}
}

// Holder is the pid of a process in ps whose executable lies inside dir, 0
// when none does. Symlinks in dir are resolved like those of the executables.
func Holder(dir string, ps []procid.Proc) int {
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
