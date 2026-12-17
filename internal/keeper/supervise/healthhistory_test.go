package supervise

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func at(h int) time.Time {
	return time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC).Add(time.Duration(h) * time.Hour)
}

// test:health-history-records-transitions-only (D-493): a source that stays
// bad is one event, not one per check; its recovery is one event; a recovery
// of something that never failed is nothing, and a restart (a fresh read of the
// file) repeats nothing. The line format is the one foreman web reads.
func TestHealthHistoryRecordsTransitionsOnly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	RecordHealth(dir, "docker", HealthOK, "", at(0)) // nothing to recover from
	RecordHealth(dir, "docker", HealthBad, "container web-1 exited", at(1))
	RecordHealth(dir, "docker", HealthBad, "container web-1 exited", at(2))
	RecordHealth(dir, "health_fail", HealthBad, "3 failures", at(3)) // another source, its own episode
	RecordHealth(dir, "docker", HealthOK, "", at(4))
	RecordHealth(dir, "docker", HealthOK, "", at(5))
	got := ReadHealth(dir)
	if len(got) != 3 {
		t.Fatalf("events = %+v, want 3 (docker bad, health_fail bad, docker ok)", got)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "run", HealthFileName))
	wantFirst := `{"at":"2026-12-10T01:00:00Z","source":"docker","state":"bad","detail":"container web-1 exited"}`
	if first, _, _ := strings.Cut(string(raw), "\n"); first != wantFirst {
		t.Fatalf("first line %q, want %q", first, wantFirst)
	}
	if got[2].Source != "docker" || got[2].State != HealthOK || !got[2].At.Equal(at(4)) {
		t.Fatalf("recovery event = %+v", got[2])
	}
}

// test:health-history-is-bounded (D-493): events older than the window are
// dropped when the next one is written, the file never holds more than
// HealthMax events, and a long detail is cut.
func TestHealthHistoryIsBounded(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	RecordHealth(dir, "docker", HealthBad, "old", at(0))
	RecordHealth(dir, "docker", HealthOK, "", at(1))
	late := at(0).Add(HealthWindow + time.Hour)
	RecordHealth(dir, "docker", HealthBad, strings.Repeat("x", 1000), late)
	got := ReadHealth(dir)
	if len(got) != 1 || !got[0].At.Equal(late) || len(got[0].Detail) > HealthDetailMax+len("…") {
		t.Fatalf("after the window: %d events, first %+v", len(got), got)
	}
	d2 := t.TempDir()
	for i := range 3 * HealthMax {
		state := HealthBad
		if i%2 == 1 {
			state = HealthOK
		}
		RecordHealth(d2, "docker", state, "n", late.Add(time.Duration(i)*time.Second))
	}
	got = ReadHealth(d2)
	if len(got) != HealthMax {
		t.Fatalf("events = %d, want the cap %d", len(got), HealthMax)
	}
	if !got[len(got)-1].At.Equal(late.Add(time.Duration(3*HealthMax-1) * time.Second)) {
		t.Fatalf("the newest event was dropped: %+v", got[len(got)-1])
	}
}

// test:keeper-records-outages-in-health-history (D-493): the outage the keeper
// publishes in state.json (D-326) is also an episode in the health history:
// bad with its reason when it begins, ok when the service is well again.
func TestKeeperRecordsOutagesInHealthHistory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var sick atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if sick.Load() {
			http.Error(w, "no", 500)
		}
	}))
	defer srv.Close()
	sp := spec(t, "svc", "block")
	sp.Health, sp.RestartUnhealthy = srv.URL, time.Hour
	s, clk, _ := newSup()
	t.Cleanup(func() { s.Stop("svc", 0) })
	if err := s.Start(sp, false); err != nil {
		t.Fatal(err)
	}
	s.Reconcile(ctx, []Spec{sp})
	sick.Store(true)
	s.Reconcile(ctx, []Spec{sp})
	bad := clk.Now()
	clk.Advance(10 * time.Minute)
	s.Reconcile(ctx, []Spec{sp})
	sick.Store(false)
	s.Reconcile(ctx, []Spec{sp})
	got := ReadHealth(sp.Dir)
	if len(got) != 2 || got[0].Source != ReasonHealth || got[0].State != HealthBad || got[0].At.After(bad) ||
		got[1].Source != ReasonHealth || got[1].State != HealthOK || got[1].At.Before(bad.Add(10*time.Minute)) {
		t.Fatalf("history = %+v, want health bad then ok", got)
	}
}
