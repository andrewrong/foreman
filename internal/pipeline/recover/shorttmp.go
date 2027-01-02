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
		if err := shorttmp.RemoveAll(p); err != nil {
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
	now, ok := shorttmp.FileTimeNow(root, now)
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

// WindowTmp is shorttmp.WindowTmp.
type WindowTmp = shorttmp.WindowTmp

// CleanWindowTmp is the cleaning inside the windows' own TMPDIRs (D-736); w
// carries the root, the home and the switch, free and onVolume are
// VolumeFree's reading. It returns the log lines.
func CleanWindowTmp(w WindowTmp, now time.Time, free int, onVolume bool) []string {
	wall, ok := shorttmp.FileTimeNow(w.Root, now)
	if !ok {
		return nil
	}
	w.Now, w.OnVolume, w.Pressed = wall, onVolume, onVolume && free < shorttmp.LowFree
	return w.Due(now)
}

// VolumeFree is shorttmp.Gauge.VolumeFree of the tmp root.
func VolumeFree(root string) (int, bool) { return shorttmp.Gauge{Root: root}.VolumeFree() }

// GoCacheCap is shorttmp.CacheCap.
func GoCacheCap(base int64, free int, ok bool) int64 { return shorttmp.CacheCap(base, free, ok) }

// ReclaimPressure is the part of the periodic cleaning that only a RAM disk
// gets (shorttmp.SweepPressure); free is VolumeFree's reading.
func ReclaimPressure(root, home string, now time.Time, free int) ([]string, error) {
	now, ok := shorttmp.FileTimeNow(root, now)
	if !ok {
		return nil, nil
	}
	windows := shorttmp.WindowNames(home)
	return shorttmp.SweepPressure(root, now, free, func(name string) bool { return windows[name] })
}

// TmpPressureLine is the daemon's log line of a sweep that found less than
// shorttmp.LowFree free; cache is what the trim left, measured here when the
// trim was skipped. free and onVolume are VolumeFree's reading. ok is false with
// room enough or off a volume of its own, and then nothing is measured (D-702).
func TmpPressureLine(root string, free int, onVolume bool, cache int64, skipped bool) (line string, ok bool) {
	if !onVolume || free >= shorttmp.LowFree {
		return "", false
	}
	if skipped {
		cache = shorttmp.GoCacheBytes(filepath.Join(root, "gocache"))
	}
	return fmt.Sprintf("tmp pressure: %d%% free, go cache %d MiB, largest: %s", free, cache>>20, shorttmp.LargestEntries(root, 3)), true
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
	wall, ok := shorttmp.FileTimeNow(dir, now)
	if !ok {
		return 0, 0, 0, nil
	}
	if maxBytes <= 0 {
		maxBytes = shorttmp.GoCacheMaxBytes
	}
	return shorttmp.TrimGoCache(dir, wall, shorttmp.GoCacheMaxAge, maxBytes)
}

// GoCacheSkipped reports that err is TrimGoCache finding the cache in use
// (D-599): nothing was deleted.
func GoCacheSkipped(err error) bool { return errors.Is(err, shorttmp.ErrGoCacheInUse) }

// GoCacheStuck judges a run of skipped trims that began at since: it is stuck
// when it has lasted shorttmp.GoCacheSkipWarn and the entries under root exceed
// the cap (maxBytes <= 0 is the default cap). used and limit are for the log.
func GoCacheStuck(root string, since, now time.Time, maxBytes int64) (used, limit int64, stuck bool) {
	if now.Sub(since) < shorttmp.GoCacheSkipWarn {
		return 0, 0, false
	}
	if limit = maxBytes; limit <= 0 {
		limit = shorttmp.GoCacheMaxBytes
	}
	used = shorttmp.GoCacheBytes(filepath.Join(root, "gocache"))
	return used, limit, used > limit
}

// TmpUsage words how full the file system of the tmp root is, for the daemon's
// sweep log.
func TmpUsage(root string) string {
	if free, ok := (shorttmp.Gauge{Root: root}).FreePercent(); ok {
		return fmt.Sprintf("%d%% free", free)
	}
	return "free share unknown"
}
