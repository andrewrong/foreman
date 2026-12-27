package shorttmp

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const windowEntry = 1 << 16

// windowRig is a user home with window caches and the log of the passes.
type windowRig struct {
	t     *testing.T
	home  string
	now   time.Time
	c     WindowCaches
	lines []string
}

func newWindowRig(t *testing.T, maxEntries int) *windowRig {
	return &windowRig{t: t, home: t.TempDir(), now: time.Unix(1_800_000_000, 0), c: WindowCaches{MaxBytes: int64(maxEntries) * windowEntry}}
}

func (r *windowRig) dir(window string, more ...string) string {
	return filepath.Join(append([]string{r.home, "Library", "Caches", "foreman-window", window}, more...)...)
}

// entry puts one cache entry last used age ago into the go-build of window.
func (r *windowRig) entry(window string, i int, age time.Duration) string {
	return mkEntry(r.t, r.dir(window, "go-build", "ab"), entryName(i, "d"), windowEntry, age, r.now)
}

func (r *windowRig) pass() {
	var wg sync.WaitGroup
	r.c.Start(r.home, r.now, &wg, func(l string) { r.lines = append(r.lines, l) })
	wg.Wait()
}

func (r *windowRig) want(there bool, paths ...string) {
	r.t.Helper()
	for _, p := range paths {
		if exists(p) != there {
			r.t.Errorf("%s: exists = %v, want %v", strings.TrimPrefix(p, r.home), !there, there)
		}
	}
}

// test:window-go-cache-trims-oldest-first (D-657): over the cap the least
// recently used entries go, down to the low-water mark.
func TestWindowGoCacheTrimsOldestFirst(t *testing.T) {
	r := newWindowRig(t, 3)
	newest, oldest := r.entry("p-1", 1, 10*time.Hour), r.entry("p-1", 2, 40*time.Hour)
	third, second := r.entry("p-1", 3, 20*time.Hour), r.entry("p-1", 4, 30*time.Hour)
	r.pass()
	r.want(false, oldest, second) // 3 entries would still be over 90% of the cap
	r.want(true, third, newest)
}

// test:window-go-cache-drops-entries-unused-for-two-days (D-657): the age
// limit works under the cap too. An mtime may be an hour older than the last
// use, so only an mtime over 49h proves two unused days.
func TestWindowGoCacheDropsEntriesUnusedForTwoDays(t *testing.T) {
	r := newWindowRig(t, 100)
	old := []string{r.entry("p-1", 1, 50*time.Hour), r.entry("p-1", 2, 90*24*time.Hour), r.entry("q-2", 1, 72*time.Hour)}
	keep := []string{r.entry("p-1", 3, 40*time.Hour), r.entry("p-1", 4, 48*time.Hour+30*time.Minute)}
	r.pass()
	r.want(false, old...)
	r.want(true, keep...)
}

// test:window-go-cache-leaves-siblings (D-657): only go-build is touched.
func TestWindowGoCacheLeavesSiblings(t *testing.T) {
	r := newWindowRig(t, 1)
	var keep []string
	for _, s := range []string{"gomod", "gopath", "uv", "npm", "pnpm", "pnpm12", "pnpm-meta", "mise", "xdg"} {
		keep = append(keep, mkEntry(t, r.dir("p-1", s, "ab"), entryName(1, "d"), windowEntry, 100*time.Hour, r.now))
	}
	gone := r.entry("p-1", 1, 100*time.Hour)
	r.entry("p-1", 2, 99*time.Hour)
	r.pass()
	r.want(false, gone)
	r.want(true, keep...) // older than two days, and still there
}

// test:window-go-cache-counts-each-window (D-657)
func TestWindowGoCacheCountsEachWindow(t *testing.T) {
	r := newWindowRig(t, 3)
	under := []string{r.entry("p-1", 1, 40*time.Hour), r.entry("p-1", 2, 39*time.Hour),
		r.entry("q-2", 1, 38*time.Hour), r.entry("q-2", 2, 37*time.Hour)}
	over := r.entry("r-3", 1, 10*time.Hour)
	for i := 2; i <= 4; i++ {
		r.entry("r-3", i, time.Duration(10-i)*time.Hour)
	}
	r.pass()
	r.want(true, under...)
	r.want(false, over)
}

// test:window-go-cache-keeps-recently-used (D-657): Go refreshes an mtime at
// most hourly, so an mtime under two hours old may be a use within the hour.
func TestWindowGoCacheKeepsRecentlyUsed(t *testing.T) {
	r := newWindowRig(t, 1)
	old := r.entry("p-1", 1, 3*time.Hour)
	recent := []string{r.entry("p-1", 2, 110*time.Minute), r.entry("p-1", 3, 30*time.Minute), r.entry("p-1", 4, time.Minute)}
	r.pass()
	r.want(false, old)
	r.want(true, recent...)
}

// test:window-go-cache-never-follows-symlinks (D-657)
func TestWindowGoCacheNeverFollowsSymlinks(t *testing.T) {
	r := newWindowRig(t, 1)
	out := t.TempDir()
	plant := func(dir string) []string {
		return []string{mkEntry(t, dir, entryName(1, "d"), windowEntry, 100*time.Hour, r.now),
			mkEntry(t, dir, entryName(2, "d"), windowEntry, 99*time.Hour, r.now)}
	}
	link := func(target, name string) {
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
	}
	var keep []string
	keep = append(keep, plant(filepath.Join(out, "window", "go-build", "ab"))...)
	link(filepath.Join(out, "window"), r.dir("a-window"))
	keep = append(keep, plant(filepath.Join(out, "build", "ab"))...)
	link(filepath.Join(out, "build"), r.dir("b-build", "go-build"))
	keep = append(keep, plant(filepath.Join(out, "sub"))...)
	link(filepath.Join(out, "sub"), r.dir("c-sub", "go-build", "ab"))
	keep = append(keep, plant(filepath.Join(out, "entry"))...)
	link(keep[len(keep)-2], r.dir("d-entry", "go-build", "ab", entryName(1, "d")))
	link(filepath.Join(out, "created"), r.dir("e-lock", "go-build", GoCacheLockName))
	r.entry("e-lock", 1, 100*time.Hour)
	r.entry("e-lock", 2, 99*time.Hour)
	real := r.entry("z-real", 1, 100*time.Hour)
	r.entry("z-real", 2, 99*time.Hour)
	r.pass()
	r.want(true, keep...)
	r.want(false, filepath.Join(out, "created"), real)
}

// test:window-go-cache-logs-error-once (D-657): an unreadable entry does not
// stop the others and is not logged again on the next pass.
func TestWindowGoCacheLogsErrorOnce(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	r := newWindowRig(t, 1)
	if err := os.MkdirAll(r.dir("no-build"), 0o700); err != nil {
		t.Fatal(err)
	}
	r.pass() // a window without go-build is no error
	if len(r.lines) != 0 {
		t.Fatalf("log = %q, want nothing", r.lines)
	}
	r.entry("a-bad", 1, 100*time.Hour)
	bad := r.dir("a-bad", "go-build", "ab")
	if err := os.Chmod(bad, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(bad, 0o700) })
	gone := r.entry("b-good", 1, 100*time.Hour)
	r.entry("b-good", 2, 99*time.Hour)
	for range 3 {
		r.now = r.now.Add(time.Hour)
		r.pass()
	}
	r.want(false, gone)
	n := 0
	for _, l := range r.lines {
		if strings.Contains(l, "a-bad") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("error for a-bad logged %d times in %q, want once", n, r.lines)
	}
}

// test:window-go-cache-skips-while-in-use (D-657): a command holding the
// in-use lock (D-599) keeps the cache whole.
func TestWindowGoCacheSkipsWhileInUse(t *testing.T) {
	r := newWindowRig(t, 1)
	a := r.entry("p-1", 1, 100*time.Hour)
	r.entry("p-1", 2, 99*time.Hour)
	lock, err := LockGoCacheShared(r.dir("p-1", "go-build"))
	if err != nil {
		t.Fatal(err)
	}
	r.pass()
	r.want(true, a)
	lock.Close()
	r.now = r.now.Add(time.Hour)
	r.pass()
	r.want(false, a)
}

// test:window-go-cache-walks-hourly (D-657)
func TestWindowGoCacheWalksHourly(t *testing.T) {
	r := newWindowRig(t, 1)
	r.pass()
	a := r.entry("p-1", 1, 100*time.Hour)
	r.entry("p-1", 2, 99*time.Hour)
	r.now = r.now.Add(59 * time.Minute)
	r.pass()
	r.want(true, a)
	r.now = r.now.Add(time.Minute)
	r.pass()
	r.want(false, a)
}
