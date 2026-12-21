package shorttmp

import (
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// GoCacheMaxAge is how long a Go build cache entry may go unused before the
// sweep trims it (D-570). Go refreshes an entry's mtime on use at most hourly,
// so 24h never drops what a running build still needs; Go's own trim waits 5
// days, which on a RAM disk is too long.
const GoCacheMaxAge = 24 * time.Hour

// goCacheTrimMax bounds the files one TrimGoCache call removes, so a Tick that
// finds a huge cache is not held up; the next sweep continues.
const goCacheTrimMax = 20000

var (
	cacheSubdir = regexp.MustCompile(`^[0-9a-f]{2}$`)
	cacheEntry  = regexp.MustCompile(`^[0-9a-f]{64}-[ad]$`)
)

// TrimGoCache removes the entry files of the Go build cache at dir (named
// <64 hex>-a or -d, in two-hex subdirectories) whose mtime is older than maxAge,
// the same rule as Go's cache.Trim. Subdirectories, README, trim.txt and every
// other file stay. It returns how many files went and how many bytes that
// freed; a missing cache is not an error and the first removal error is
// returned after the rest were tried.
func TrimGoCache(dir string, now time.Time, maxAge time.Duration) (files int, freed int64, err error) {
	subs, rerr := os.ReadDir(dir)
	if rerr != nil {
		if os.IsNotExist(rerr) {
			return 0, 0, nil
		}
		return 0, 0, rerr
	}
	for _, sub := range subs {
		if !sub.IsDir() || !cacheSubdir.MatchString(sub.Name()) {
			continue
		}
		ents, _ := os.ReadDir(filepath.Join(dir, sub.Name()))
		for _, e := range ents {
			if files >= goCacheTrimMax {
				return files, freed, err
			}
			if !cacheEntry.MatchString(e.Name()) {
				continue
			}
			fi, ierr := e.Info()
			if ierr != nil || !fi.Mode().IsRegular() || now.Sub(fi.ModTime()) <= maxAge {
				continue
			}
			if xerr := os.Remove(filepath.Join(dir, sub.Name(), e.Name())); xerr != nil {
				if err == nil && !os.IsNotExist(xerr) {
					err = xerr
				}
				continue
			}
			files++
			freed += fi.Size()
		}
	}
	return files, freed, err
}
