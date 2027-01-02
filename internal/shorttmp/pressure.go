package shorttmp

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// The free shares of the RAM disk (percent) below which cleaning gets harder
// (D-629). They apply only to a tmp root that is a volume of its own.
const (
	LowFree      = 30
	CriticalFree = 15
)

// pressureIdle is how long nothing must have changed in a directory that a
// short RAM disk reclaims early.
const pressureIdle = 2 * time.Hour

// VolumeFree is FreePercent of a tmp root that is a mounted volume of its own;
// ok is false for a plain directory (the SSD fallback), whose fill level says
// nothing about what may be deleted.
func (g Gauge) VolumeFree() (int, bool) {
	root, err := os.Stat(g.Root)
	parent, perr := os.Stat(filepath.Dir(filepath.Clean(g.Root)))
	if err != nil || perr != nil || root.Sys().(*syscall.Stat_t).Dev == parent.Sys().(*syscall.Stat_t).Dev {
		return 0, false
	}
	return g.FreePercent()
}

// CacheCap is the Go build cache's cap at this free share: the configured one
// (base <= 0 is GoCacheMaxBytes), half of it below LowFree and a sixth below
// CriticalFree (6, 3 and 1 GiB). ok is VolumeFree's.
func CacheCap(base int64, free int, ok bool) int64 {
	if base <= 0 {
		base = GoCacheMaxBytes
	}
	switch {
	case ok && free < CriticalFree:
		return base / 6
	case ok && free < LowFree:
		return base / 2
	}
	return base
}

// The in-use lock of a temp directory is a flock on the directory itself: a
// user holds it shared, a sweep deletes only under the exclusive one. The kernel
// drops it when the holder dies, and the descriptor is close-on-exec, so there
// is no stale mark and no child keeps it.

var errReplaced = errors.New("the path names another directory now")

// lockPath opens p and locks it, and checks that p still names what was locked:
// the names are reused.
func lockPath(p string, how int) (*os.File, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(f.Fd()), how); err == nil {
		locked, lerr := f.Stat()
		named, nerr := os.Lstat(p)
		if err = errors.Join(lerr, nerr); err == nil && !os.SameFile(locked, named) {
			err = errReplaced
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// HoldDir takes the shared in-use lock of dir until release, creating the
// directory anew when a sweep removed it first. Like ShareGoCache it only logs a
// lock it cannot get: a check must not fail for its bookkeeping.
func HoldDir(dir string) (release func()) {
	var err error
	for range 3 {
		if err = os.MkdirAll(dir, 0o700); err != nil {
			break
		}
		var f *os.File
		if f, err = lockPath(dir, unix.LOCK_SH); err == nil {
			// Unlock, not only close: a child forked meanwhile shares the open file
			// until it execs, and would keep the lock past release.
			return func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN); _ = f.Close() }
		}
		if !errors.Is(err, errReplaced) && !errors.Is(err, os.ErrNotExist) {
			break
		}
	}
	slog.Warn("tmp in-use lock unavailable; a sweep may remove the directory", "dir", dir, "err", err)
	return func() {}
}

// removeUnheld removes p when nobody holds its lock and idle, asked under the
// exclusive lock, says so. What cannot be locked is kept.
func removeUnheld(p string, idle func() bool) (bool, error) {
	f, err := lockPath(p, unix.LOCK_EX|unix.LOCK_NB)
	if err != nil {
		return false, nil
	}
	defer func() { _ = f.Close() }()
	if !idle() {
		return false, nil
	}
	err = RemoveAll(p)
	return err == nil, err
}

// SweepPressure is the cleaning of a RAM disk that does not wait for MaxAge
// (D-629). Entries of <root>/gotmp with nothing changed inside for 2 h go at any
// fill level; below LowFree so do the temp directories no Run or window owns,
// unless keep claims them. Below CriticalFree those whose user holds them go
// after 30 min; ship gate, test and gotmp entries belong to other processes,
// which may be quiet longer, and keep the 2 h. A gotmp that is not a real
// directory is left alone. free is VolumeFree's reading. It returns the names it
// removed, relative to root.
func SweepPressure(root string, now time.Time, free int, keep func(name string) bool) (removed []string, first error) {
	held := pressureIdle
	if free < CriticalFree {
		held = 30 * time.Minute
	}
	unheld := now.Add(-pressureIdle)
	cuts := map[string]time.Time{} // name → newest change that still counts as idle
	gotmp := filepath.Join(root, GotmpDir)
	if fi, err := os.Lstat(gotmp); err == nil && fi.IsDir() {
		work, _ := os.ReadDir(gotmp)
		for _, e := range work {
			cuts[filepath.Join(GotmpDir, e.Name())] = unheld
		}
	}
	if free < LowFree {
		ents, _ := os.ReadDir(root)
		for _, e := range ents {
			cut := unheld
			switch k, _, _ := Classify(e.Name()); k {
			case KindHealth, KindWarmScratch, KindLangWarm, KindCheckout:
				cut = now.Add(-held)
			case KindGate, KindTest:
			default:
				continue
			}
			if e.IsDir() && !keep(e.Name()) {
				cuts[e.Name()] = cut
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(cuts)) {
		p := filepath.Join(root, name)
		if fi, err := os.Lstat(p); err != nil || fi.Mode()&os.ModeSymlink != 0 || int(fi.Sys().(*syscall.Stat_t).Uid) != os.Getuid() {
			continue
		}
		gone, err := removeUnheld(p, func() bool { return idleSince(p, cuts[name]) })
		if gone {
			removed = append(removed, name)
		}
		if first == nil {
			first = err
		}
	}
	return removed, first
}

// idleSince reports that nothing at or inside p was changed after cut; what
// cannot be read counts as changed.
func idleSince(p string, cut time.Time) bool {
	return filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err == nil && fi.ModTime().After(cut) {
			err = errRecent
		}
		return err
	}) == nil
}

var errRecent = errors.New("recently changed")

// The fixed names foreman creates directly under a tmp root, beside the kinds of
// Classify; their writers use these.
const (
	GotmpDir       = "gotmp"
	CargoTargetDir = "cargo-target"
	OnboardPrefix  = "onboard-"
	rrkeepDir      = "rrkeep"
)

// ours reports that the top-level entry name of a tmp root is foreman's: a kind
// Classify knows, or one of the fixed directories and prefixes it creates.
func ours(name string) bool {
	if kind, _, _ := Classify(name); kind != KindUnknown {
		return true
	}
	return name == GotmpDir || name == CargoTargetDir || name == rrkeepDir || strings.HasPrefix(name, OnboardPrefix)
}

// LargestEntries words the n largest of foreman's own entries of root other than
// the Go build cache, by allocated size. Anything else under root is never looked
// into (D-702): a shared tmp root holds other programs' data.
func LargestEntries(root string, n int) string {
	ents, _ := os.ReadDir(root)
	sizes := map[string]int64{}
	var names []string
	for _, e := range ents {
		if e.Name() == "gocache" || !ours(e.Name()) {
			continue
		}
		names = append(names, e.Name())
		_ = filepath.WalkDir(filepath.Join(root, e.Name()), func(_ string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if fi, ierr := d.Info(); ierr == nil {
					sizes[e.Name()] += allocatedBytes(fi)
				}
			}
			return nil
		})
	}
	sort.SliceStable(names, func(i, j int) bool { return sizes[names[i]] > sizes[names[j]] })
	out := make([]string, 0, n)
	for _, name := range names[:min(n, len(names))] {
		out = append(out, fmt.Sprintf("%s %d MiB", name, sizes[name]>>20))
	}
	return strings.Join(out, ", ")
}
