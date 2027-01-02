package sched

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/resource/history"
	"github.com/andrewrong/foreman/internal/resource/meter"
	"github.com/andrewrong/foreman/internal/shorttmp"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// pressureEnv is a Scheduler over its own tmp root whose free share the test
// sets; lines collects the daemon log.
type pressureEnv struct {
	s     *Scheduler
	home  string
	root  string
	clk   *clock.Fake
	now   time.Time
	free  int
	lines []string
}

func newPressureEnv(t *testing.T) *pressureEnv {
	t.Helper()
	s, home := multiEnv(t, newTestProject().project("a"))
	e := &pressureEnv{s: s, home: home, root: t.TempDir(), clk: s.d.Clock.(*clock.Fake), free: 50}
	e.now = fsNow(t, e.root)
	s.d.TmpRoot = e.root
	s.d.TmpFree = func() (int, bool) { return e.free, true }
	s.d.Logf = func(f string, a ...any) { e.lines = append(e.lines, fmt.Sprintf(f, a...)) }
	return e
}

// sweep runs one Tick far enough after the previous one for a tmp sweep.
func (e *pressureEnv) sweep(t *testing.T) {
	t.Helper()
	e.clk.Advance(tmpSweepEvery)
	if _, err := e.s.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// file writes size bytes at rel under the root and dates it and every
// directory above it (below the root) age ago.
func (e *pressureEnv) file(t *testing.T, rel string, size int, age time.Duration) string {
	t.Helper()
	p := filepath.Join(e.root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	when := e.now.Add(-age)
	for q := p; q != e.root; q = filepath.Dir(q) {
		if err := os.Chtimes(q, when, when); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func present(t *testing.T, want bool, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); (err == nil) != want {
			t.Errorf("%s: present=%v, want %v", p, err == nil, want)
		}
	}
}

func cacheName(i int) string {
	return filepath.Join("gocache", "cd", fmt.Sprintf("%s%02x-d", strings.Repeat("cd", 31), i))
}

// test:tmp-pressure-lowers-go-cache-cap (D-629): the cap is the configured one
// with 30% or more free, half of it below 30% and a sixth below 15%.
func TestTmpPressureLowersGoCacheCap(t *testing.T) {
	for _, c := range []struct{ free, left int }{{30, 7}, {29, 3}, {14, 1}} {
		e := newPressureEnv(t)
		e.free, e.s.d.GoCacheMaxBytes = c.free, 8<<16
		var paths []string
		for i := range 8 + 1 {
			paths = append(paths, e.file(t, cacheName(i), 1<<16, time.Duration(10-i)*time.Hour))
		}
		e.sweep(t)
		left := 0
		for _, p := range paths {
			if _, err := os.Lstat(p); err == nil {
				left++
			}
		}
		if left != c.left {
			t.Errorf("%d%% free: %d entries left, want %d", c.free, left, c.left)
		}
	}
}

// test:tmp-pressure-cap-governs-stuck-warning (D-629): a cache under the
// configured cap but over the lowered one is stuck when it cannot be trimmed.
func TestTmpPressureCapGovernsStuckWarning(t *testing.T) {
	e := newPressureEnv(t)
	e.free, e.s.d.GoCacheMaxBytes = 20, 8<<16
	for i := range 5 {
		e.file(t, cacheName(i), 1<<16, time.Hour)
	}
	lock, err := shorttmp.LockGoCacheShared(filepath.Join(e.root, "gocache"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	e.sweep(t)
	e.clk.Advance(shorttmp.GoCacheSkipWarn)
	e.sweep(t)
	if log := strings.Join(e.lines, "\n"); !strings.Contains(log, "WARNING go cache trim skipped") {
		t.Errorf("no stuck warning for a cache over the lowered cap:\n%s", log)
	}
}

// test:tmp-gotmp-idle-reclaimed (D-629): entries of gotmp with nothing changed
// inside for 2 h go, at any free share: another process may sit quiet in one.
// gotmp and other shared dirs stay.
func TestTmpGotmpIdleReclaimed(t *testing.T) {
	e := newPressureEnv(t)
	old := e.file(t, "gotmp/go-build1/b001/x.a", 1, 3*time.Hour)
	deep := e.file(t, "gotmp/go-build2/b001/x.a", 1, 3*time.Hour)
	fresh := e.file(t, "gotmp/go-build2/b002/y.a", 1, time.Minute)
	recent := e.file(t, "gotmp/go-build3/x.a", 1, 31*time.Minute)
	cargo := e.file(t, "cargo-target/debug/x", 1, 100*time.Hour)
	keep := e.file(t, "rrkeep/x", 1, 100*time.Hour)
	e.sweep(t)
	present(t, false, filepath.Dir(filepath.Dir(old)))
	present(t, true, deep, fresh, recent, cargo, keep)

	e.free = 14
	e.sweep(t)
	present(t, true, recent, deep, fresh, filepath.Join(e.root, "gotmp"), cargo, keep)
}

// test:tmp-pressure-skips-linked-gotmp (D-629): a gotmp that is a link leads out
// of the root; nothing behind it is deleted.
func TestTmpPressureSkipsLinkedGotmp(t *testing.T) {
	e := newPressureEnv(t)
	outside := newPressureEnv(t)
	old := outside.file(t, "go-build1/x.a", 1, 100*time.Hour)
	if err := os.Symlink(outside.root, filepath.Join(e.root, "gotmp")); err != nil {
		t.Fatal(err)
	}
	e.free = 14
	e.sweep(t)
	present(t, true, old)
}

// test:tmp-pressure-reclaims-idle-temp-dirs (D-629): below 30% free the health,
// gate and test leftovers idle for 2 h do not wait 48 h. Below 15% those whose
// user holds them (health, warm-up, checkout) go after 30 min; the dirs of
// other processes (ship gate, tests) still after 2 h. A Run's dir that is not
// live yet quiet for under an hour, a registered window, a running health check
// and anything with a recent file inside are kept.
func TestTmpPressureReclaimsIdleTempDirs(t *testing.T) {
	e := newPressureEnv(t)
	if err := os.MkdirAll(filepath.Join(e.home, "windows", "w1"), 0o700); err != nil {
		t.Fatal(err)
	}
	idle := []string{}
	for _, d := range []string{"fm-hl-0a0a0a", "fg.111", "fws-0a1b2c-9", "foreman-checkout-1234567", "bpr1234567890"} {
		idle = append(idle, filepath.Dir(filepath.Dir(e.file(t, d+"/sub/f", 1, 3*time.Hour))))
	}
	var held, others []string // quiet 31 min
	for _, d := range []string{"fm-hl-0c0c0c", "fws-0a1b2c-8", "foreman-checkout-7654321", "fw-1234567890"} {
		held = append(held, e.file(t, d+"/f", 1, 31*time.Minute))
	}
	for _, d := range []string{"fg.222", "bpr9876543210"} {
		others = append(others, e.file(t, d+"/f", 1, 31*time.Minute))
	}
	run := e.file(t, "fm-r1-0d0d0d/f", 1, 31*time.Minute) // a Run waiting to go on
	deep := e.file(t, "fg.333/a/b/old", 1, 3*time.Hour)
	fresh := e.file(t, "fg.333/a/b/new", 1, time.Minute)
	window := e.file(t, shorttmp.WindowName(e.home, "w1")+"/f", 1, 100*time.Hour)
	busy := e.file(t, "fm-hl-0b0b0b/f", 1, 3*time.Hour)
	defer shorttmp.HoldDir(filepath.Dir(busy))()
	other := e.file(t, "notes/f", 1, 100*time.Hour)

	e.sweep(t) // 50% free: nothing is older than 48 h
	present(t, true, idle...)
	e.free = 29
	e.sweep(t)
	present(t, false, idle...)
	present(t, true, deep, fresh, window, busy, other, run)
	present(t, true, append(held, others...)...)
	e.free = 14
	e.sweep(t)
	present(t, false, held...)
	present(t, true, others...)
	present(t, true, deep, fresh, window, busy, other, run)
}

// test:tmp-pressure-logs-largest-entries (D-629): below 30% free each sweep logs
// one line with the free share, the cache size and the three largest other
// entries of foreman's own (D-702: an entry that is not foreman's is never
// looked at); with more free there is none.
func TestTmpPressureLogsLargestEntries(t *testing.T) {
	e := newPressureEnv(t)
	for name, size := range map[string]int{"cargo-target/a": 4 << 20, "rrkeep/a": 3 << 20, "gotmp/a": 2 << 20, "fg.5/a": 1 << 16, "data/a": 8 << 20, "com.apple.launchd.x/a": 6 << 20} {
		e.file(t, name, size, time.Minute)
	}
	e.file(t, cacheName(1), 1<<20, time.Minute)
	pressure := func() (out []string) {
		for _, l := range e.lines {
			if strings.HasPrefix(l, "tmp pressure:") {
				out = append(out, l)
			}
		}
		return out
	}
	e.sweep(t)
	if got := pressure(); len(got) != 0 {
		t.Errorf("a pressure line at 50%% free: %q", got)
	}
	e.free = 29
	e.sweep(t)
	want := "tmp pressure: 29% free, go cache 1 MiB, largest: cargo-target 4 MiB, rrkeep 3 MiB, gotmp 2 MiB"
	if got := pressure(); len(got) != 1 || got[0] != want {
		t.Errorf("pressure lines %q, want %q", got, want)
	}
}

// test:tmp-low-hold-lifts-after-cleaning (D-629): the hold on new sessions does
// not stop the sweep, and the space it frees lifts the hold.
func TestTmpLowHoldLiftsAfterCleaning(t *testing.T) {
	e := newPressureEnv(t)
	stores, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), e.clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	gauge := &diskGauge{root: e.root, capacity: 1 << 20}
	w := &history.Watcher{Hist: history.New(stores.Global, e.clk), Meters: meter.NewStore(), Config: meter.DefaultConfig(), Clock: e.clk, Loc: time.UTC, Tmp: gauge}
	e.s.d.TmpFree = gauge.VolumeFree
	e.s.d.Halted = w.TmpLow
	leftover := e.file(t, "fg.999/big", 15<<16, 3*time.Hour) // 15/16 of the volume
	watch := func(held bool) {
		t.Helper()
		if err := w.Tick(context.Background()); err != nil || e.s.halted() != held {
			t.Fatalf("held %v, err %v, want held %v", e.s.halted(), err, held)
		}
	}
	watch(true)
	e.sweep(t)
	present(t, false, leftover)
	watch(false)
}

// diskGauge is a volume of capacity bytes holding the files under root.
type diskGauge struct {
	root     string
	capacity int64
}

func (g *diskGauge) VolumeFree() (int, bool) {
	var used int64
	_ = filepath.WalkDir(g.root, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, ierr := d.Info(); ierr == nil {
				used += fi.Size()
			}
		}
		return nil
	})
	return int(max(0, g.capacity-used) * 100 / g.capacity), true
}
func (g *diskGauge) FreePercent() (int, bool) { return g.VolumeFree() }
func (g *diskGauge) CacheBytes() int64        { return 0 }

// test:tmp-pressure-off-outside-ram-disk (D-629): a tmp root that is not a
// mounted volume of its own (the SSD fallback) keeps what was kept before,
// however full its disk is.
func TestTmpPressureOffOutsideRamDisk(t *testing.T) {
	e := newPressureEnv(t)
	e.s.d.TmpFree = nil
	gotmp := e.file(t, "gotmp/go-build1/x.a", 1, 40*time.Hour)
	gate := e.file(t, "fg.111/f", 1, 40*time.Hour)
	e.sweep(t)
	present(t, true, gotmp, gate)
	if _, ok := (shorttmp.Gauge{Root: e.root}).VolumeFree(); ok {
		t.Error("a plain directory was taken for a volume of its own")
	}
	if _, ok := (shorttmp.Gauge{Root: "/dev"}).VolumeFree(); !ok {
		t.Error("a mount point was not taken for a volume of its own")
	}
}

// test:tick-cleans-window-tmp (D-736): the daemon's Tick reports what it would
// remove from a window's TMPDIR and removes it only once the switch is on; it
// looks hourly, and on every sweep when the RAM disk is short.
func TestTickCleansWindowTmp(t *testing.T) {
	e := newPressureEnv(t)
	if err := os.MkdirAll(filepath.Join(e.home, "windows", "demo"), 0o700); err != nil {
		t.Fatal(err)
	}
	e.s.d.TmpChanged = func(string) time.Time { return time.Time{} }
	// the real listing has its own test in shorttmp; a CI image may lack lsof
	e.s.d.TmpOpen = func() (map[uint64]bool, error) { return map[uint64]bool{}, nil }
	dir := shorttmp.WindowName(e.home, "demo")
	stale := e.file(t, filepath.Join(dir, "stale", "f"), 3<<20, 4*24*time.Hour)
	young := e.file(t, filepath.Join(dir, "young", "f"), 1, time.Hour)
	log := func() string { out := strings.Join(e.lines, "\n"); e.lines = nil; return out }

	e.sweep(t)
	present(t, true, stale, young)
	if got := log(); !strings.Contains(got, "window tmp demo: would remove stale (3 MiB, idle 96h)") {
		t.Fatalf("report-only log:\n%s", got)
	}
	if got := shorttmp.WindowTmpStatus(e.home, time.UTC); !strings.Contains(got, "demo") || !strings.Contains(got, "平时会删 1 项") {
		t.Fatalf("status:\n%s", got)
	}

	e.s.d.WindowTmpApply = true
	e.sweep(t) // within the hour: nothing happens
	present(t, true, stale)
	e.clk.Advance(time.Hour)
	e.sweep(t)
	present(t, false, stale)
	present(t, true, young)
	if got := log(); !strings.Contains(got, "window tmp demo: removed stale (3 MiB, idle 96h)") {
		t.Fatalf("apply log:\n%s", got)
	}

	// short of space: the next sweep does not wait for the hour
	cache := e.file(t, filepath.Join(dir, "node-compile-cache", "f"), 1, 3*time.Hour)
	e.free = shorttmp.LowFree - 1
	e.sweep(t)
	present(t, false, cache)
	present(t, true, young)
}
