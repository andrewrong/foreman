package failure

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// holdForeman stores a requirement that waits for a foreman fix, as the
// requirement row of such a hold looks (D-138 2).
func holdForeman(t *testing.T, ctx context.Context, db *sqlite.DB, id, reason string, count int) {
	t.Helper()
	raw, err := json.Marshal(model.ForemanHold{
		ForemanDefect: model.ForemanDefect{Reason: reason, Evidence: "log: " + reason}, Count: count})
	if err != nil {
		t.Fatal(err)
	}
	err = db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO requirements (id, kind, source, priority, spec_version, spec, branch,
			hold, req_counters, status, size, flow, foreman_defect)
			VALUES (?, 'feature', 'owner', 'P2', 1, '{}', ?, 'foreman', '{}', 'submitted', 's', 'blueprint', ?)`,
			id, "foreman/"+id, string(raw))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// D-138 2: a held requirement is entered once in the foreman issue log per
// hold and listed in foreman status for as long as it is held.
func TestForemanHoldIsLoggedAndListed(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC))
	dir := t.TempDir()
	s, err := sqlite.Open(ctx, dir, clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := os.MkdirAll(filepath.Join(dir, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	log := NewIssueLog(dir, clk)
	holdForeman(t, ctx, s.Work, "R-demo-3", "CI reads a PR body line foreman does not write", 1)
	for i := 0; i < 2; i++ {
		RecordForemanHolds(ctx, s.Work, log)
	}
	var entries []IssueEntry
	for _, e := range log.Entries() {
		if e.Class == ClassForeman {
			entries = append(entries, e)
		}
	}
	if len(entries) != 1 || entries[0].Where != "R-demo-3" || !strings.Contains(entries[0].Reason, "PR body line") || entries[0].Command != "R-demo-3#1" {
		t.Fatalf("issue log entries = %+v, want one for the hold", entries)
	}
	lines := strings.Join(HeldLines(ctx, s.Work), "\n")
	if !strings.Contains(lines, "R-demo-3") || !strings.Contains(lines, "PR body line") {
		t.Errorf("status lines do not list the held requirement:\n%s", lines)
	}
	// the same requirement held again: a second hold is a second entry
	if err := s.Work.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE requirements SET foreman_defect = json_set(foreman_defect, '$.count', 2) WHERE id = 'R-demo-3'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	RecordForemanHolds(ctx, s.Work, log)
	n := 0
	for _, e := range log.Entries() {
		if e.Class == ClassForeman {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d foreman entries after the second hold, want 2", n)
	}
}
