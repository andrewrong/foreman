package e2e

import (
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
)

// TestBlueprintDrainHoldsNewSessions (D-148, D-140): while keeper has the daemon
// draining, a blueprint requirement that reaches coding starts no session, its
// coder Run stays pending (a drain waits for running Runs, so none may be
// marked running without a launch); after the drain ends the same Run starts
// and the requirement finishes.
func TestBlueprintDrainHoldsNewSessions(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	_, a, clk, cfg := worldTuned(t, q, func(*app.Config) {})
	hooks := a.LifecycleHooks(cfg.Clock)
	hooks.Drain(2 * time.Hour)
	insertBlueprintReq(t, a)
	for i := 0; i < 30; i++ {
		if err := bpTick(t, a, clk, true); err != nil {
			t.Fatal(err)
		}
	}
	if n, st := coderRuns(t, a); q.Launches(api.RoleCoder) != 0 || n > 1 || (n == 1 && st != "pending:") {
		t.Fatalf("during the drain: %d launches, coder runs %d %q, want none started and at most one pending Run", q.Launches(api.RoleCoder), n, st)
	}
	var running int
	Query(t, a, `SELECT count(*) FROM runs WHERE status = 'running'`, &running)
	if running != 0 {
		t.Fatalf("%d Runs running during the drain, want none", running)
	}
	hooks.Resume()
	driveBlueprint(t, a, clk, 200, "done")
	if q.Launches(api.RoleCoder) != 1 {
		t.Errorf("%d coder launches after the drain, want 1", q.Launches(api.RoleCoder))
	}
}
