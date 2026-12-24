package sched

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/shorttmp"
	"github.com/andrewrong/foreman/internal/spec/model"
)

func ownTmpName(home, id string) string {
	sum := sha256.Sum256([]byte(filepath.Join(home, "runs", id)))
	return "fm-" + id + "-" + hex.EncodeToString(sum[:])[:6]
}

func ageDir(t *testing.T, root, name string, now time.Time, age time.Duration) string {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Join(p, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	when := now.Add(-age)
	for _, q := range []string{filepath.Join(p, "x"), p} {
		if err := os.Chtimes(q, when, when); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// test:tick-sweeps-tmp-root-periodically (D-569): the daemon's Tick, not only
// its startup, reclaims leftovers under the tmp root: the old directory of an
// ended Run and of a foreign home, a stale warm-up scratch; it keeps the
// directory of a live Run however old, shared caches, and anything young; it
// looks again only every ten minutes.
func TestTickSweepsTmpRootPeriodically(t *testing.T) {
	ctx := context.Background()
	s, home := multiEnv(t, newTestProject().project("a"))
	root := t.TempDir()
	s.d.TmpRoot = root
	clk := s.d.Clock.(*clock.Fake)
	now := fsNow(t, root) // file times are the file system's; the sweep never runs ahead of them
	week := 8 * 24 * time.Hour

	req := model.Requirement{ID: "R-a-1", Kind: "feature", Source: "owner", Priority: "P2", Flow: model.FlowBlueprint, SpecVersion: 1,
		Branch: "b", Size: "s", Status: "submitted", Spec: model.Spec{Goal: "g"}}
	if err := state.InsertRequirement(ctx, s.d.DB, req); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `INSERT INTO runs (id, req_id, step_id, role, status, scope, spec_version, dir, config_rev, input, pid, pid_start, started_at) VALUES ('live', 'R-a-1', NULL, 'coder', 'running', 'requirement', 1, ?, 0, '{}', 4242, 't0', '2026-11-01T00:00:00.000000000Z')`, t.TempDir())

	live := ageDir(t, root, ownTmpName(home, "live"), now, week)
	ended := ageDir(t, root, ownTmpName(home, "ended"), now, week)
	foreign := ageDir(t, root, "fm-r1-0a1b2c", now, week)
	scratch := ageDir(t, root, "fws-0a1b2c-123456", now, week)
	cache := ageDir(t, root, "gocache", now, week)
	young := ageDir(t, root, "fm-r2-0a1b2c", now, time.Minute)

	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{ended, foreign, scratch} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s survived the Tick (err %v)", filepath.Base(p), err)
		}
	}
	for _, p := range []string{live, cache, young} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s was removed: %v", filepath.Base(p), err)
		}
	}

	// the Go build cache is trimmed by entry age in the same sweep (D-570)
	h := strings.Repeat("ef", 32)
	oldEntry := filepath.Join(cache, "ef", h+"-a")
	youngEntry := filepath.Join(cache, "ef", h+"-d")
	if err := os.MkdirAll(filepath.Join(cache, "ef"), 0o700); err != nil {
		t.Fatal(err)
	}
	for p, age := range map[string]time.Duration{oldEntry: 30 * time.Hour, youngEntry: time.Hour} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}

	again := ageDir(t, root, "fm-r3-0a1b2c", now, week)
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(oldEntry); err != nil {
		t.Errorf("the cache was trimmed again within ten minutes: %v", err)
	}
	if _, err := os.Lstat(again); err != nil {
		t.Errorf("a second sweep ran within ten minutes: %v", err)
	}
	clk.Advance(11 * time.Minute)
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(again); !os.IsNotExist(err) {
		t.Errorf("the next sweep did not reclaim it (err %v)", err)
	}
	if _, err := os.Lstat(oldEntry); !os.IsNotExist(err) {
		t.Errorf("the old cache entry survived the sweep (err %v)", err)
	}
	if _, err := os.Lstat(youngEntry); err != nil {
		t.Errorf("the young cache entry was removed: %v", err)
	}
}

func fsNow(t *testing.T, root string) time.Time {
	t.Helper()
	now, ok := shorttmp.FSNow(root)
	if !ok {
		t.Fatal("no file system time")
	}
	return now
}

// cacheEntries writes one Go cache entry file per age under root/gocache and
// returns their paths, each last used age before the file system's now.
func cacheEntries(t *testing.T, root string, now time.Time, ages ...time.Duration) []string {
	t.Helper()
	var out []string
	for _, age := range ages {
		sub := filepath.Join(root, "gocache", "ab")
		if err := os.MkdirAll(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(sub, fmt.Sprintf("%s%02x-d", strings.Repeat("ab", 31), int(age/time.Minute)%256))
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		when := now.Add(-age)
		if err := os.Chtimes(p, when, when); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

// test:tmp-gocache-keeps-refreshed-entry (D-575): a Tick whose clock runs a
// month ahead of the file system (a test's fake clock sharing the owner's
// FOREMAN_TMP_ROOT) never trims an entry Go refreshed within the day: Go
// refreshes an entry it uses at most hourly, so an entry used an hour or a
// day minus a minute ago may be in the importcfg of a running build.
func TestTmpGocacheKeepsRefreshedEntry(t *testing.T) {
	ctx := context.Background()
	s, _ := multiEnv(t, newTestProject().project("a"))
	root := t.TempDir()
	s.d.TmpRoot = root
	s.d.Clock.(*clock.Fake).Advance(30 * 24 * time.Hour)
	now := fsNow(t, root)
	kept := cacheEntries(t, root, now, 10*time.Minute, 61*time.Minute, 23*time.Hour+30*time.Minute)
	gone := cacheEntries(t, root, now, 25*time.Hour)[0]

	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	for _, p := range kept {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("an entry used within the day was trimmed: %v", err)
		}
	}
	if _, err := os.Lstat(gone); !os.IsNotExist(err) {
		t.Errorf("an entry unused for 25h survived (err %v)", err)
	}
}

// test:tmp-gocache-trim-needs-file-time (D-575): when the sweep cannot read the
// file system's own time (a root it may not write into, as under a sandbox),
// it trims nothing instead of believing the scheduler's clock, which in a test
// is a fake one a month ahead (the 2026-12-22 wipe of the live GOCACHE).
func TestTmpGocacheTrimNeedsFileTime(t *testing.T) {
	ctx := context.Background()
	s, _ := multiEnv(t, newTestProject().project("a"))
	root := t.TempDir()
	s.d.TmpRoot = root
	s.d.Clock.(*clock.Fake).Advance(30 * 24 * time.Hour)
	now := fsNow(t, root)
	fresh := cacheEntries(t, root, now, time.Minute, 20*time.Minute)
	young := ageDir(t, root, "fm-r2-0a1b2c", now, time.Minute) // the same holds for the leftover sweep
	if err := os.Chmod(root, 0o500); err != nil {              // gocache stays writable, the root does not
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o700) })

	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	for _, p := range fresh {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("a fresh entry was trimmed on a clock the file system does not confirm: %v", err)
		}
	}
	if _, err := os.Lstat(young); err != nil {
		t.Errorf("a young leftover directory was reclaimed on a clock the file system does not confirm: %v", err)
	}
}

// test:tmp-gocache-trim-by-size-on-tick (D-580): a Tick over a Go cache larger
// than its cap (Deps.GoCacheMaxBytes, 2.5 entries of 64 KiB here; zero means 6 GiB) removes the oldest entries
// that are still under a day old until it is under the cap, and keeps the
// newer ones.
func TestTmpGocacheTrimBySizeOnTick(t *testing.T) {
	ctx := context.Background()
	s, _ := multiEnv(t, newTestProject().project("a"))
	root := t.TempDir()
	s.d.TmpRoot = root
	s.d.GoCacheMaxBytes = 5 << 15
	now := fsNow(t, root)
	sub := filepath.Join(root, "gocache", "cd")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	entry := func(i int, age time.Duration) string {
		q := filepath.Join(sub, fmt.Sprintf("%s%02x-a", strings.Repeat("cd", 31), i))
		if err := os.WriteFile(q, make([]byte, 1<<16), 0o600); err != nil {
			t.Fatal(err)
		}
		when := now.Add(-age)
		if err := os.Chtimes(q, when, when); err != nil {
			t.Fatal(err)
		}
		return q
	}
	oldest, middle, newest := entry(1, 10*time.Hour), entry(2, 5*time.Hour), entry(3, time.Hour)

	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(oldest); !os.IsNotExist(err) {
		t.Errorf("the oldest entry survived a cache over the cap (err %v)", err)
	}
	for _, p := range []string{middle, newest} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("an entry was trimmed although the cache is under the cap without the oldest: %v", err)
		}
	}
}

// test:tmp-gocache-trim-low-water-on-tick (D-584): a Tick over a cache that is
// over its cap leaves it at 90% of the cap, so the entries a build adds before
// the following sweep do not push it over the cap again.
func TestTmpGocacheTrimLowWaterOnTick(t *testing.T) {
	ctx := context.Background()
	s, _ := multiEnv(t, newTestProject().project("a"))
	root := t.TempDir()
	s.d.TmpRoot = root
	s.d.GoCacheMaxBytes = 8 << 16
	now := fsNow(t, root)
	sub := filepath.Join(root, "gocache", "cd")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	var paths []string
	for i := 0; i < 9; i++ {
		q := filepath.Join(sub, fmt.Sprintf("%s%02x-a", strings.Repeat("cd", 31), i))
		if err := os.WriteFile(q, make([]byte, 1<<16), 0o600); err != nil {
			t.Fatal(err)
		}
		when := now.Add(-time.Duration(10-i) * time.Hour)
		if err := os.Chtimes(q, when, when); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, q)
	}
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	left := 0
	for _, p := range paths {
		if _, err := os.Lstat(p); err == nil {
			left++
		}
	}
	if left != 7 {
		t.Errorf("%d entries left after the sweep, want 7 (90%% of the 8-entry cap, not 8)", left)
	}
}

// test:go-cache-trim-under-cap-on-tick (D-606): a Tick over a cache that is over
// its cap but holds only entries used within the last hour trims it by itself,
// least recently used first, and logs no warning.
func TestGoCacheTrimUnderCapOnTick(t *testing.T) {
	ctx := context.Background()
	s, _ := multiEnv(t, newTestProject().project("a"))
	root := t.TempDir()
	s.d.TmpRoot = root
	s.d.GoCacheMaxBytes = 2 << 16
	var logs []string
	s.d.Logf = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	now := fsNow(t, root)
	sub := filepath.Join(root, "gocache", "cd")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	var paths []string
	for i := 0; i < 5; i++ {
		q := filepath.Join(sub, fmt.Sprintf("%s%02x-a", strings.Repeat("cd", 31), i))
		if err := os.WriteFile(q, make([]byte, 1<<16), 0o600); err != nil {
			t.Fatal(err)
		}
		when := now.Add(-time.Duration(i+1) * 10 * time.Minute)
		if err := os.Chtimes(q, when, when); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, q)
	}
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	for i, p := range paths { // paths[0] is the most recently used
		_, err := os.Lstat(p)
		if want := i == 0; (err == nil) != want {
			t.Errorf("entry %d (used %d min ago) kept=%v, want %v", i, (i+1)*10, err == nil, want)
		}
	}
	if strings.Contains(strings.Join(logs, "\n"), "WARNING") {
		t.Errorf("a trim that got under the cap logged a warning: %q", logs)
	}
}

// test:go-cache-trim-skip-warns-on-tick (D-599): a Tick finding the Go cache in
// use (a shared in-use lock held) deletes nothing, however old; once the skips
// have gone on past shorttmp-bound GoCacheSkipWarn with the cache over its cap
// it logs a WARNING saying so, and trims again when the user is gone.
func TestGoCacheTrimSkipWarnsOnTick(t *testing.T) {
	ctx := context.Background()
	s, _ := multiEnv(t, newTestProject().project("a"))
	root := t.TempDir()
	s.d.TmpRoot = root
	s.d.GoCacheMaxBytes = 1
	var logs []string
	s.d.Logf = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	clk := s.d.Clock.(*clock.Fake)
	clk.Advance(30 * 24 * time.Hour)
	now := fsNow(t, root)
	old := cacheEntries(t, root, now, 48*time.Hour)[0]
	user, err := shorttmp.LockGoCacheShared(filepath.Join(root, "gocache"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(old); err != nil {
		t.Errorf("an entry was trimmed under a live user: %v", err)
	}
	if strings.Contains(strings.Join(logs, "\n"), "WARNING go cache trim skipped") {
		t.Errorf("warned after the first skip: %q", logs)
	}
	clk.Advance(shorttmp.GoCacheSkipWarn + time.Minute)
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(old); err != nil {
		t.Errorf("an entry was trimmed under a live user: %v", err)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "WARNING go cache trim skipped") {
		t.Errorf("no warning after long skipping while over the cap: %q", logs)
	}
	user.Close()
	clk.Advance(11 * time.Minute)
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(old); !os.IsNotExist(err) {
		t.Errorf("an old entry survived once the cache was idle (err %v)", err)
	}
}

// test:tick-sweeps-gate-and-health-leftovers (D-601): the Tick reclaims an old
// gate scratch (fg.<pid>) and an old health dir (fm-hl-<tag>) and keeps the
// young ones.
func TestTickSweepsGateAndHealthLeftovers(t *testing.T) {
	ctx := context.Background()
	s, _ := multiEnv(t, newTestProject().project("a"))
	root := t.TempDir()
	s.d.TmpRoot = root
	now := fsNow(t, root)
	week := 8 * 24 * time.Hour

	oldGate := ageDir(t, root, "fg.1234567", now, week)
	oldHealth := ageDir(t, root, "fm-hl-0a1b2c", now, week)
	youngGate := ageDir(t, root, "fg.7654321", now, time.Minute)
	youngHealth := ageDir(t, root, "fm-hl-1a2b3c", now, time.Minute)

	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{oldGate, oldHealth} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s survived the Tick (err %v)", filepath.Base(p), err)
		}
	}
	for _, p := range []string{youngGate, youngHealth} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("young %s was reclaimed: %v", filepath.Base(p), err)
		}
	}
}
