package shorttmp

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func mkAged(t *testing.T, root, name string, age time.Duration, now time.Time) string {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Join(p, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	when := now.Add(-age)
	for _, q := range []string{filepath.Join(p, "sub"), p} {
		if err := os.Chtimes(q, when, when); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// test:tmp-sweep-reclaims-orphans (D-569): every known kind of leftover is
// removed once it is older than its bound; younger ones stay.
func TestTmpSweepReclaimsOrphans(t *testing.T) {
	root := t.TempDir()
	now := time.Unix(1_800_000_000, 0)
	old := 30 * 24 * time.Hour
	gone := []string{"fm-r1-0a1b2c", "fws-0a1b2c-123456", "fw-1234567890", "fw-0a1b2c3d", "fm4006900797", "fmw123456789", "foreman-checkout-77"}
	for _, n := range gone {
		mkAged(t, root, n, old, now)
	}
	young := []string{"fm-r2-0a1b2c", "fws-0a1b2c-9", "fm4006900798"}
	for _, n := range young {
		mkAged(t, root, n, time.Minute, now)
	}
	removed, err := Sweep(root, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != len(gone) {
		t.Errorf("removed %v, want %d entries", removed, len(gone))
	}
	for _, n := range gone {
		if exists(filepath.Join(root, n)) {
			t.Errorf("%s is old and was not reclaimed", n)
		}
	}
	for _, n := range young {
		if !exists(filepath.Join(root, n)) {
			t.Errorf("%s is young and was removed", n)
		}
	}
}

// test:tmp-sweep-keeps-protected-and-live (D-569): shared caches, health TMPDIRs
// and unknown names are never removed however old; the judge can keep a live
// Run's directory and reap one at once.
func TestTmpSweepKeepsProtectedAndLive(t *testing.T) {
	root := t.TempDir()
	now := time.Unix(1_800_000_000, 0)
	old := 30 * 24 * time.Hour
	for _, n := range []string{"gocache", "gotmp", "cargo-target", "rrkeep", "fm-hl-0a1b2c", "notes", "fm-live-0a1b2c", "fm-dead-0a1b2c"} {
		mkAged(t, root, n, old, now)
	}
	mkAged(t, root, "fm-fresh-0a1b2c", time.Minute, now)
	if err := os.WriteFile(filepath.Join(root, "fm4006900797"), nil, 0o600); err != nil { // a file, not a directory
		t.Fatal(err)
	}
	judge := func(e Entry) Verdict {
		switch e.RunID {
		case "live":
			return Keep
		case "fresh":
			return Reap
		}
		return Undecided
	}
	if _, err := Sweep(root, now, judge); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"gocache", "gotmp", "cargo-target", "rrkeep", "fm-hl-0a1b2c", "notes", "fm-live-0a1b2c", "fm4006900797"} {
		if !exists(filepath.Join(root, n)) {
			t.Errorf("%s must be kept", n)
		}
	}
	for _, n := range []string{"fm-dead-0a1b2c", "fm-fresh-0a1b2c"} {
		if exists(filepath.Join(root, n)) {
			t.Errorf("%s must be reclaimed", n)
		}
	}
}

// A directory is as new as its newest direct child: a session that writes into
// its TMPDIR keeps it.
func TestTmpSweepUsesNewestChild(t *testing.T) {
	root := t.TempDir()
	now := time.Unix(1_800_000_000, 0)
	p := mkAged(t, root, "fm-r1-0a1b2c", 30*24*time.Hour, now)
	fresh := now.Add(-time.Minute)
	if err := os.Chtimes(filepath.Join(p, "sub"), fresh, fresh); err != nil {
		t.Fatal(err)
	}
	if _, err := Sweep(root, now, nil); err != nil {
		t.Fatal(err)
	}
	if !exists(p) {
		t.Error("a directory with a recently written child was removed")
	}
}

// test:tmp-sweep-age-bound (D-569): a non-run directory goes when its newest
// mtime is older than 48h and not before.
func TestTmpSweepAgeBound(t *testing.T) {
	root := t.TempDir()
	now := time.Unix(1_800_000_000, 0)
	mkAged(t, root, "fws-0a1b2c-1", 47*time.Hour, now)
	mkAged(t, root, "fmw123456789", 49*time.Hour, now)
	mkAged(t, root, "foreman-checkout-5", 47*time.Hour, now)
	mkAged(t, root, "fw-1234567890", 49*time.Hour, now)
	removed, err := Sweep(root, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 2 || exists(filepath.Join(root, "fmw123456789")) || exists(filepath.Join(root, "fw-1234567890")) ||
		!exists(filepath.Join(root, "fws-0a1b2c-1")) || !exists(filepath.Join(root, "foreman-checkout-5")) {
		t.Fatalf("removed %v, want only the 49h old fmw123456789 and fw-1234567890", removed)
	}
}

// test:tmp-gauge-reads-root (D-569): the free share of the file system and the
// size of the shared Go build cache directory.
func TestTmpGaugeReadsRoot(t *testing.T) {
	root := t.TempDir()
	g := Gauge{Root: root}
	if free, ok := g.FreePercent(); !ok || free < 0 || free > 100 {
		t.Fatalf("FreePercent = %d, %v", free, ok)
	}
	if n := g.CacheBytes(); n != 0 {
		t.Fatalf("CacheBytes without gocache = %d, want 0", n)
	}
	if err := os.MkdirAll(filepath.Join(root, "gocache", "ab"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, size := range map[string]int{"gocache/x": 1000, "gocache/ab/y": 234} {
		if err := os.WriteFile(filepath.Join(root, name), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if n := g.CacheBytes(); n != 1234 {
		t.Fatalf("CacheBytes = %d, want 1234", n)
	}
	if _, ok := (Gauge{}).FreePercent(); ok {
		t.Fatal("a gauge without a root must report nothing")
	}
}

// test:tmp-window-names-follow-registry (D-569): the TMPDIR names of the
// registered windows are those the window code derives for them.
func TestTmpWindowNamesFollowRegistry(t *testing.T) {
	home := t.TempDir()
	for _, id := range []string{"req-1", "dev"} {
		if err := os.MkdirAll(filepath.Join(home, "windows", id), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	got := WindowNames(home)
	if len(got) != 2 || !got[WindowName(home, "req-1")] || !got[WindowName(home, "dev")] {
		t.Fatalf("WindowNames = %v", got)
	}
	if k, _, _ := Classify(WindowName(home, "dev")); k != KindWindow && k != KindLangWarm {
		t.Fatalf("a window's name %q is of kind %v", WindowName(home, "dev"), k)
	}
	if len(WindowNames(filepath.Join(home, "none"))) != 0 {
		t.Fatal("no windows dir, no names")
	}
}
