package e2e

import (
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
)

// TestDrainCollectsFinishedCheckE2e (D-533): a blueprint requirement whose L0
// check is executing when keeper starts a drain keeps that check. When it ends
// during the drain the next Tick records its result (the check Run ends), so
// the drain waits on nothing and keeper may switch at once; the follow-up
// reviewer session is held until the drain ends and then starts.
func TestDrainCollectsFinishedCheckE2e(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	var queued []func()
	_, a, clk, cfg := WorldTuned(t, q, func(c *app.Config) {
		c.SpawnCheck = func(run func()) { queued = append(queued, run) }
	})
	hooks := a.LifecycleHooks(cfg.Clock)
	InsertBlueprintReq(t, a)
	for i := 0; i < 80 && len(queued) == 0; i++ {
		if err := BpTick(t, a, clk, true); err != nil {
			t.Fatal(err)
		}
	}
	if len(queued) == 0 {
		t.Fatal("no L0 check started, want one in flight before the drain")
	}
	hooks.Drain(2 * time.Hour)
	for _, run := range queued {
		run() // the check ends while the daemon drains
	}
	for i := 0; i < 3; i++ {
		if err := BpTick(t, a, clk, true); err != nil {
			t.Fatal(err)
		}
	}
	var live int
	Query(t, a, `SELECT count(*) FROM runs WHERE role = 'check' AND status IN ('pending', 'running', 'killing')`, &live)
	if live != 0 {
		t.Fatalf("%d check Runs still live after the drain Ticks, want the finished check recorded", live)
	}
	if st := hooks.State(); !st.Ready || len(st.WaitingOn) != 0 {
		t.Fatalf("drain state ready=%v waiting=%v, want ready at once", st.Ready, st.WaitingOn)
	}
	if n := q.Launches(api.RoleReviewer); n != 0 {
		t.Fatalf("%d reviewer launches during the drain, want none", n)
	}
	hooks.Resume()
	DriveBlueprint(t, a, clk, 200, "done")
	if n := q.Launches(api.RoleCoder); n != 1 {
		t.Errorf("%d coder launches, want 1: the check result must not rerun the coder", n)
	}
}
