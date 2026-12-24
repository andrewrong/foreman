package recover

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/shorttmp"
)

// The per-Run short TMPDIR (D-102) is fm-<run id>-<tag> directly under the real
// path of /tmp, where tag is six hex digits of a hash of the run directory
// path (internal/sandbox/launch.ShortTmpTag). This package may not import
// sandbox, so the few lines that find and remove it are repeated here and
// pinned by a test in internal/app. The tag makes a name belong to one
// FOREMAN_HOME: another instance's directory of the same run id is never
// removed or swept by this one.

const shortTmpTagLen = 6

func shortTmpTag(runDir string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(runDir)))
	return hex.EncodeToString(sum[:])[:shortTmpTagLen]
}

// shortTmpParse splits fm-<run id>-<tag>.
func shortTmpParse(name string) (runID, tag string, ok bool) {
	rest, ok := strings.CutPrefix(name, "fm-")
	if !ok {
		return "", "", false
	}
	i := strings.LastIndexByte(rest, '-')
	if i < 1 || len(rest)-i-1 != shortTmpTagLen {
		return "", "", false
	}
	for _, c := range rest[i+1:] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", "", false
		}
	}
	return rest[:i], rest[i+1:], true
}

// RemoveShortTmp removes the short TMPDIR of the Run whose run directory is
// runDir (D-102). Only a real directory owned by this user is touched; an empty
// or missing root is not an error (the composition root supplies
// launch.ShortTmpRoot, tests supply none).
func RemoveShortTmp(root, runDir string) error {
	id, tag := filepath.Base(runDir), shortTmpTag(runDir)
	_, err := sweepShortTmp(root, func(rid, rtag string) bool { return rid != id || rtag != tag })
	return err
}

// SweepShortTmp is the startup half of D-102: it removes every fm-* directory
// under root that belongs to this home (the tag matches <home>/runs/<run id>)
// and whose Run is not live (pending, running or killing). It returns how many
// it removed.
func SweepShortTmp(root, home string, live map[string]bool) (int, error) {
	return sweepShortTmp(root, func(id, tag string) bool {
		return live[id] || tag != shortTmpTag(filepath.Join(RunsDir(home), id))
	})
}

// sweepShortTmp removes the fm-* directories that keep() rejects.
func sweepShortTmp(root string, keep func(runID, tag string) bool) (int, error) {
	if root == "" {
		return 0, nil
	}
	ents, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	removed := 0
	var first error
	for _, e := range ents {
		id, tag, ok := shortTmpParse(e.Name())
		if !ok || keep(id, tag) {
			continue
		}
		p := filepath.Join(root, e.Name())
		fi, err := os.Lstat(p)
		if err != nil || !fi.IsDir() {
			continue
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
			continue
		}
		if err := removeTree(p); err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		removed++
	}
	return removed, first
}

// ReclaimTmp is the periodic half of D-569: it removes the leftovers under root
// (shorttmp.Sweep). The directory of a Run that live does not list is
// reclaimed whatever home's tag it carries, once it has been quiet for
// shorttmp.RunGrace; a live Run's directory is kept whatever its age; the
// TMPDIR of a window registered under home is kept. Directories of other
// kinds go when older than shorttmp.MaxAge. It returns the names it removed.
func ReclaimTmp(root, home string, live map[string]bool, now time.Time) ([]string, error) {
	now, ok := fileTimeNow(root, now)
	if !ok {
		return nil, nil
	}
	windows := shorttmp.WindowNames(home)
	return shorttmp.Sweep(root, now, func(e shorttmp.Entry) shorttmp.Verdict {
		switch {
		case windows[e.Name]:
			return shorttmp.Keep
		case e.Kind != shorttmp.KindRun:
			return shorttmp.Undecided
		case live[e.RunID] || e.Age < shorttmp.RunGrace:
			return shorttmp.Keep
		}
		return shorttmp.Reap
	})
}

// fileTimeNow is now, held back to the file system's time: file times are
// wall-clock times, and a clock that runs ahead of them (a fake one) must not
// make a young file look old. ok is false when the file system's time cannot be
// read (a root the process may not write into, as under a sandbox): then the
// clock cannot be checked and callers must delete nothing by age (D-575).
func fileTimeNow(dir string, now time.Time) (time.Time, bool) {
	wall, ok := FSNow(dir)
	if !ok {
		return time.Time{}, false
	}
	if now.After(wall) {
		return wall, true
	}
	return now, true
}

// TrimGoCache is the cache half of D-570: it trims the Go build cache under
// root (the shared gocache directory) of entries unused for
// shorttmp.GoCacheMaxAge, then the oldest ones while the entries exceed
// shorttmp.GoCacheMaxBytes (D-580), and returns how many files and bytes went
// and the bytes of entries left; maxBytes <= 0 means the default cap. The age is
// judged against the file system's time read inside the cache directory itself
// (writable whenever the trim can delete anything), never against the
// scheduler's clock alone; without that time nothing is trimmed (D-575).
func TrimGoCache(root string, now time.Time, maxBytes int64) (files int, freed, left int64, err error) {
	dir := filepath.Join(root, "gocache")
	wall, ok := fileTimeNow(dir, now)
	if !ok {
		return 0, 0, 0, nil
	}
	if maxBytes <= 0 {
		maxBytes = shorttmp.GoCacheMaxBytes
	}
	return shorttmp.TrimGoCache(dir, wall, shorttmp.GoCacheMaxAge, maxBytes)
}

// Re-exports for the tmp sweep: the Go cache cap (D-580), in-use skip and size (D-599).
var ErrGoCacheInUse = shorttmp.ErrGoCacheInUse

const GoCacheMaxBytes, GoCacheSkipWarn = shorttmp.GoCacheMaxBytes, shorttmp.GoCacheSkipWarn

func GoCacheBytes(root string) int64 { return shorttmp.GoCacheBytes(filepath.Join(root, "gocache")) }

// FSNow reads the file system's own idea of now: the mtime of a file made in
// root this instant.
func FSNow(root string) (time.Time, bool) {
	f, err := os.CreateTemp(root, ".probe-")
	if err != nil {
		return time.Time{}, false
	}
	defer os.Remove(f.Name())
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return time.Time{}, false
	}
	return fi.ModTime(), true
}

// TmpUsage words how full the file system of the tmp root is, for the daemon's
// sweep log.
func TmpUsage(root string) string {
	if free, ok := (shorttmp.Gauge{Root: root}).FreePercent(); ok {
		return fmt.Sprintf("%d%% free", free)
	}
	return "free share unknown"
}
