package shorttmp

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

// GoCacheMaxAge is how long a Go build cache entry may go unused before the
// sweep trims it (D-570). Go refreshes an entry's mtime on use at most hourly,
// so 24h never drops what a running build still needs; Go's own trim waits 5
// days, which on a RAM disk is too long.
const GoCacheMaxAge = 24 * time.Hour

// GoCacheMaxBytes caps the entries of the Go build cache on the RAM disk
// (D-580): beyond it the sweep removes the oldest entries first, whatever their
// age, because a busy day can fill the disk with entries all younger than
// GoCacheMaxAge.
const GoCacheMaxBytes int64 = 6 << 30

// GoCacheLowWaterPercent is where a trim stops once the entries are over the
// cap (D-584): below the cap, so what a build adds before the next sweep does
// not put the cache over it again.
const GoCacheLowWaterPercent = 90

// GoCacheMinTrimAge is the grace of the size trim (D-606, amends D-596): an
// entry touched within it is removed for size only when the cache is still over
// its cap after every older entry has gone. Go refreshes an entry's mtime on use
// only when it is older than an hour, so the grace cannot vouch for a build; the
// real protection is the in-use lock (D-599). The grace only orders the removal
// (least recently used first, recent ones last), so the cache always gets under
// its cap by itself.
const GoCacheMinTrimAge = 10 * time.Minute

// goCacheTrimMax bounds the files one TrimGoCache call removes, so a Tick that
// finds a huge cache is not held up; the next sweep continues.
const goCacheTrimMax = 100000

var (
	cacheSubdir = regexp.MustCompile(`^[0-9a-f]{2}$`)
	cacheEntry  = regexp.MustCompile(`^[0-9a-f]{64}-[ad]$`)
)

type cacheFile struct {
	path string
	size int64
	mod  time.Time
}

// TrimGoCache removes the entry files of the Go build cache at dir (named
// <64 hex>-a or -d, in two-hex subdirectories) whose mtime is older than maxAge,
// the same rule as Go's cache.Trim; then, when maxBytes > 0 and the entries
// left are larger than that, the oldest by mtime until they are down to
// GoCacheLowWaterPercent of it (D-580, D-584). Sizes are the bytes the file
// system allocates, not the apparent size.
// Subdirectories, README, trim.txt and every other file stay. It returns how
// many files went, how many bytes that freed and the bytes of entries left; a
// missing cache is not an error and the first removal error is returned after
// the rest were tried. The size trim goes oldest first to the low-water mark,
// but stops once under maxBytes when only entries younger than GoCacheMinTrimAge
// are left (D-606).
// At most goCacheTrimMax files go per call.
//
// It first takes the cache's exclusive in-use lock without waiting (D-599); when
// a process holds the shared one it removes nothing and returns ErrGoCacheInUse.
func TrimGoCache(dir string, now time.Time, maxAge time.Duration, maxBytes int64) (files int, freed, left int64, err error) {
	return trimLocked(dir, now, maxAge, maxBytes, 0)
}

// trimLocked is TrimGoCache; with keep > 0 the size trim never removes an entry
// whose mtime is younger than it, even over the cap (D-657).
func trimLocked(dir string, now time.Time, maxAge time.Duration, maxBytes int64, keep time.Duration) (files int, freed, left int64, err error) {
	if _, serr := os.Stat(dir); serr != nil {
		if os.IsNotExist(serr) {
			return 0, 0, 0, nil
		}
		return 0, 0, 0, serr
	}
	lock, busy, lerr := lockGoCacheExclusive(dir)
	if busy {
		return 0, 0, 0, ErrGoCacheInUse
	} else if lerr != nil {
		return 0, 0, 0, lerr
	}
	defer lock.Close()
	return trimGoCache(dir, now, maxAge, maxBytes, keep)
}

func trimGoCache(dir string, now time.Time, maxAge time.Duration, maxBytes int64, keep time.Duration) (files int, freed, left int64, err error) {
	subs, rerr := os.ReadDir(dir)
	if rerr != nil {
		if os.IsNotExist(rerr) {
			return 0, 0, 0, nil
		}
		return 0, 0, 0, rerr
	}
	t := &goCacheTrim{now: now, keep: keep}
	var kept []cacheFile
	for _, sub := range subs {
		if !sub.IsDir() || !cacheSubdir.MatchString(sub.Name()) {
			continue
		}
		ents, cerr := cacheFiles(filepath.Join(dir, sub.Name()))
		if cerr != nil && !os.IsNotExist(cerr) && t.err == nil {
			t.err = cerr
		}
		for _, e := range ents {
			if now.Sub(e.mod) > maxAge && t.remove(e) {
				continue
			}
			kept = append(kept, e)
			left += e.size
		}
	}
	if maxBytes > 0 && left > maxBytes {
		left = t.trimToLowWater(kept, left, maxBytes, now)
	}
	return t.files, t.freed, left, t.err
}

// trimToLowWater removes kept (entries still there, total bytes left) oldest
// first until they are down to GoCacheLowWaterPercent of maxBytes, and returns
// the bytes left. Entries younger than GoCacheMinTrimAge go last: once under
// maxBytes the pass stops at the first of them (D-606). Those younger than
// t.keep stay.
func (t *goCacheTrim) trimToLowWater(kept []cacheFile, left, maxBytes int64, now time.Time) int64 {
	sort.Slice(kept, func(i, j int) bool {
		if !kept[i].mod.Equal(kept[j].mod) {
			return kept[i].mod.Before(kept[j].mod)
		}
		return kept[i].path < kept[j].path
	})
	target := maxBytes / 100 * GoCacheLowWaterPercent
	for _, e := range kept {
		if left <= target || t.files >= goCacheTrimMax || now.Sub(e.mod) < t.keep {
			break
		}
		if left <= maxBytes && now.Sub(e.mod) < GoCacheMinTrimAge {
			break // under the cap: spare the recent entries (all later ones are younger)
		}
		if t.remove(e) {
			left -= e.size
		}
	}
	return left
}

// cacheFiles lists the entry files of one two-hex subdirectory of the cache.
func cacheFiles(sub string) ([]cacheFile, error) {
	var out []cacheFile
	ents, err := os.ReadDir(sub)
	for _, de := range ents {
		if !cacheEntry.MatchString(de.Name()) {
			continue
		}
		if fi, err := de.Info(); err == nil && fi.Mode().IsRegular() {
			out = append(out, cacheFile{filepath.Join(sub, de.Name()), allocatedBytes(fi), fi.ModTime()})
		}
	}
	return out, err
}

// goCacheTrim counts what one TrimGoCache call has removed.
type goCacheTrim struct {
	files int
	freed int64
	err   error
	now   time.Time
	keep  time.Duration
}

// remove deletes e. It reports false when the per-call limit is reached or the
// removal failed; a file that is already gone counts as removed by someone else
// (go tolerates a missing entry).
func (t *goCacheTrim) remove(e cacheFile) bool {
	if t.files >= goCacheTrimMax {
		return false
	}
	if t.keep > 0 { // a long walk: the entry may have been used since it was listed
		if fi, err := os.Lstat(e.path); err == nil && t.now.Sub(fi.ModTime()) < t.keep {
			return false
		}
	}
	if err := os.Remove(e.path); err != nil {
		if !os.IsNotExist(err) {
			if t.err == nil {
				t.err = err
			}
			return false
		}
		return true
	}
	t.files++
	t.freed += e.size
	return true
}
