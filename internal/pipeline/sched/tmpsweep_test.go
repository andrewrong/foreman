package sched

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/pipeline/state"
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
	now, ok := recover.FSNow(root)
	if !ok {
		t.Fatal("no file system time")
	}
	return now
}
