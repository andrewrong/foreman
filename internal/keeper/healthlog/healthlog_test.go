package healthlog_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/healthlog"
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
	healthlog.Record(dir, "docker", healthlog.OK, "", at(0)) // nothing to recover from
	healthlog.Record(dir, "docker", healthlog.Bad, "container web-1 exited", at(1))
	healthlog.Record(dir, "docker", healthlog.Bad, "container web-1 exited", at(2))
	healthlog.Record(dir, "health_fail", healthlog.Bad, "3 failures", at(3)) // another source, its own episode
	healthlog.Record(dir, "docker", healthlog.OK, "", at(4))
	healthlog.Record(dir, "docker", healthlog.OK, "", at(5))
	got := healthlog.Read(dir)
	if len(got) != 3 {
		t.Fatalf("events = %+v, want 3 (docker bad, health_fail bad, docker ok)", got)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "run", healthlog.FileName))
	wantFirst := `{"at":"2026-12-10T01:00:00Z","source":"docker","state":"bad","detail":"container web-1 exited"}`
	if first, _, _ := strings.Cut(string(raw), "\n"); first != wantFirst {
		t.Fatalf("first line %q, want %q", first, wantFirst)
	}
	if got[2].Source != "docker" || got[2].State != healthlog.OK || !got[2].At.Equal(at(4)) {
		t.Fatalf("recovery event = %+v", got[2])
	}
}

// test:health-history-is-bounded (D-493): events older than the window are
// dropped when the next one is written, the file never holds more than
// healthlog.Max events, and a long detail is cut.
func TestHealthHistoryIsBounded(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	healthlog.Record(dir, "docker", healthlog.Bad, "old", at(0))
	healthlog.Record(dir, "docker", healthlog.OK, "", at(1))
	late := at(0).Add(healthlog.Window + time.Hour)
	healthlog.Record(dir, "docker", healthlog.Bad, strings.Repeat("x", 1000), late)
	got := healthlog.Read(dir)
	if len(got) != 1 || !got[0].At.Equal(late) || len(got[0].Detail) > healthlog.DetailMax+len("…") {
		t.Fatalf("after the window: %d events, first %+v", len(got), got)
	}
	d2 := t.TempDir()
	for i := range 3 * healthlog.Max {
		state := healthlog.Bad
		if i%2 == 1 {
			state = healthlog.OK
		}
		healthlog.Record(d2, "docker", state, "n", late.Add(time.Duration(i)*time.Second))
	}
	got = healthlog.Read(d2)
	if len(got) != healthlog.Max {
		t.Fatalf("events = %d, want the cap %d", len(got), healthlog.Max)
	}
	if !got[len(got)-1].At.Equal(late.Add(time.Duration(3*healthlog.Max-1) * time.Second)) {
		t.Fatalf("the newest event was dropped: %+v", got[len(got)-1])
	}
}
