package e2e

import (
	"context"
	"strings"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// TestLegacyRowIsRefusedAtEveryEntry: a historic legacy requirement is not
// driven by anything. The owner commands on it are explicit errors that name
// the legacy flow and change nothing, and a scheduler round starts no planner,
// sets no hold and creates no step for it (D-262).
func TestLegacyRowIsRefusedAtEveryEntry(t *testing.T) {
	t.Parallel()
	a, clk, _ := CancelWorld(t)
	ctx := context.Background()
	InsertLegacyRow(t, a, "R-old-1", model.SizeM)

	if msg, err := a.Cancel(ctx, "R-old-1"); err == nil || !strings.Contains(err.Error(), "legacy") {
		t.Errorf("cancel of a legacy row: %q, %v, want an error naming legacy", msg, err)
	}
	if msg, err := a.Resume(ctx, "R-old-1", ""); err == nil || !strings.Contains(err.Error(), "legacy") {
		t.Errorf("resume of a legacy row: %q, %v, want an error naming legacy", msg, err)
	}
	for i := 0; i < 4; i++ {
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(ctx); err != nil {
			t.Fatalf("tick: %v", err)
		}
		a.Sched.WaitSessions()
	}
	var status, hold, dropped string
	var runs, steps int
	Query(t, a, `SELECT status, hold, COALESCE(dropped_reason, '') FROM requirements WHERE id = 'R-old-1'`, &status, &hold, &dropped)
	Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-old-1'`, &runs)
	Query(t, a, `SELECT count(*) FROM steps WHERE req_id = 'R-old-1'`, &steps)
	if status != "submitted" || hold != "none" || dropped != "" || runs != 0 || steps != 0 {
		t.Errorf("legacy row changed: status %q hold %q dropped %q runs %d steps %d", status, hold, dropped, runs, steps)
	}
}
