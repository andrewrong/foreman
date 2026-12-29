// Package cachecap keeps the per-project warm caches (D-178) under a byte cap
// (D-385): it trims the least recently used Go cache entries of the live
// version and removes node-modules unit dirs the version's record no longer
// names. It never touches a version that is not the live one, and it backs off
// from a live version a session holds a lease on.
package cachecap

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/nodemods"
)

const (
	// DefaultCapBytes is the cap per project when none is configured.
	DefaultCapBytes int64 = 15 << 30
	// MinAge is how long an entry must be unused before it may be trimmed.
	MinAge = 5 * 24 * time.Hour
	// keepNum/keepDen: a trim that starts stops at this share of the cap.
	keepNum, keepDen = 4, 5

	gocacheDir = "gocache"
	leasesDir  = ".leases"
)

// entryName matches the files Go's build cache writes: <64 hex>-a (action) and
// -d (output). Anything else in the directory is never trimmed.
var entryName = regexp.MustCompile(`^[0-9a-f]{64}-[ad]$`)

// Options configure one Trim.
type Options struct {
	CapBytes int64     // <= 0 means DefaultCapBytes
	Now      time.Time // the clock reading the five-day rule is measured from
}

// Report is the outcome of one Trim.
type Report struct {
	Before, After int64  // bytes of the Go cache before and after
	Files         int    // cache entries removed
	Dirs          int    // stale node-modules dirs removed
	Total         int64  // bytes of the whole live version after the run
	Skipped       string // why something was left alone; "" when nothing was
}

// Line is the one-line summary logged per project run.
func (r Report) Line(project string) string {
	s := fmt.Sprintf("cache trim: %s before=%d after=%d files=%d dirs=%d", project, r.Before, r.After, r.Files, r.Dirs)
	if r.Skipped != "" {
		s += " skipped=" + r.Skipped
	}
	return s
}

type candidate struct {
	path string
	size int64
	used time.Time // the later of atime and mtime
}

// Trim brings the live version of master under o.CapBytes. A warm-up extends the
// live version in place (D-178), so the caller does not trim a cache that is
// being warmed (D-687).
func Trim(master string, o Options) Report {
	var rep Report
	live, err := launch.LiveVersion(master)
	if err != nil {
		return rep
	}
	ver := filepath.Join(master, live)
	capBytes := o.CapBytes
	if capBytes <= 0 {
		capBytes = DefaultCapBytes
	}
	cands, gocache, total := scan(ver)
	rep.Before, rep.After, rep.Total = gocache, gocache, total

	if gocache > capBytes {
		victims := pick(cands, gocache, capBytes*keepNum/keepDen, o.Now.Add(-MinAge))
		n, freed, ok := remove(master, live, victims, o.Now.Add(-MinAge))
		rep.Files, rep.After, rep.Total = n, gocache-freed, total-freed
		if !ok {
			rep.Skipped = "in use"
		}
	}
	dirs, freed, ok := removeStaleUnits(master, live)
	rep.Dirs, rep.Total = dirs, rep.Total-freed
	if !ok && rep.Skipped == "" {
		rep.Skipped = "in use"
	}
	return rep
}

// scan walks the live version once: the Go cache entries (trim candidates), the
// size of the whole Go cache directory and the size of the whole version.
func scan(ver string) (cands []candidate, gocache, total int64) {
	gc := filepath.Join(ver, gocacheDir) + string(filepath.Separator)
	_ = filepath.WalkDir(ver, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		total += fi.Size()
		if !strings.HasPrefix(p, gc) {
			return nil
		}
		gocache += fi.Size()
		if entryName.MatchString(d.Name()) && filepath.Dir(filepath.Dir(p)) == filepath.Join(ver, gocacheDir) {
			used := fi.ModTime()
			if at := accessTime(fi); at.After(used) {
				used = at
			}
			cands = append(cands, candidate{p, fi.Size(), used})
		}
		return nil
	})
	return
}

// pick selects the oldest entries until the cache would be at or below target,
// never one used after cutoff.
func pick(cands []candidate, size, target int64, cutoff time.Time) []candidate {
	sort.Slice(cands, func(i, j int) bool { return cands[i].used.Before(cands[j].used) })
	var out []candidate
	for _, c := range cands {
		if size <= target || !c.used.Before(cutoff) {
			break
		}
		out = append(out, c)
		size -= c.size
	}
	return out
}

// remove deletes victims in short batches, each under an exclusive try-lock on
// the live version's lease so a session cannot be reading one of them. A held
// lease stops the run (ok false): a Go cache entry may be in use right now.
func remove(master, live string, victims []candidate, cutoff time.Time) (n int, freed int64, ok bool) {
	const batch = 500
	for len(victims) > 0 {
		k := min(batch, len(victims))
		unlock, locked := lockLive(master, live)
		if !locked {
			return n, freed, false
		}
		for _, c := range victims[:k] {
			fi, err := os.Lstat(c.path)
			if err != nil || !fi.Mode().IsRegular() {
				continue
			}
			if at := accessTime(fi); at.After(cutoff) || fi.ModTime().After(cutoff) {
				continue // used since the scan
			}
			if os.Remove(c.path) == nil {
				n++
				freed += fi.Size()
			}
		}
		unlock()
		victims = victims[k:]
	}
	return n, freed, true
}

// lockLive takes the lease of the live version exclusively without waiting;
// false when a session holds it or the version is no longer live.
func lockLive(master, live string) (unlock func(), ok bool) {
	if now, err := launch.LiveVersion(master); err != nil || now != live {
		return nil, false
	}
	dir := filepath.Join(master, leasesDir)
	if os.MkdirAll(dir, 0o700) != nil {
		return nil, false
	}
	f, err := os.OpenFile(filepath.Join(dir, live), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, false
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, false
	}
	return func() { f.Close() }, true
}

// removeStaleUnits removes the node-modules dirs of the live version that its
// record does not name (older hashes, interrupted captures). Without a readable
// record nothing says which are stale, so nothing is removed.
func removeStaleUnits(master, live string) (n int, freed int64, ok bool) {
	ver := filepath.Join(master, live)
	rec, have := nodemods.LoadRecord(ver)
	if !have {
		return 0, 0, true
	}
	store := filepath.Join(ver, nodemods.StoreDir)
	ents, err := os.ReadDir(store)
	if err != nil {
		return 0, 0, true
	}
	named := map[string]bool{}
	for _, u := range rec {
		named[u.Dir] = true
	}
	var stale []string
	for _, e := range ents {
		if e.IsDir() && (!named[e.Name()] || strings.HasPrefix(e.Name(), ".dead-")) {
			stale = append(stale, e.Name())
		}
	}
	if len(stale) == 0 {
		return 0, 0, true
	}
	unlock, locked := lockLive(master, live)
	if !locked {
		return 0, 0, false
	}
	var dead []string
	for _, name := range stale {
		from := filepath.Join(store, name)
		if strings.HasPrefix(name, ".dead-") {
			dead = append(dead, from) // residue of an earlier removal
			continue
		}
		// Renamed away under the lock, deleted after it: a session that links
		// into the unit later finds it gone, never half deleted.
		to := filepath.Join(store, ".dead-"+name)
		if os.Rename(from, to) == nil {
			dead = append(dead, to)
		}
	}
	unlock()
	for _, d := range dead {
		freed += dirSize(d)
		removeAllWritable(d)
		n++
	}
	return n, freed, true
}

func dirSize(dir string) (n int64) {
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return
}

// removeAllWritable deletes a tree whose directories may be read-only.
func removeAllWritable(dir string) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	_ = os.RemoveAll(dir)
}
