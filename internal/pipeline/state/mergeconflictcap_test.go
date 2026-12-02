package state

import (
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:merge-conflict-at-fix-cap-holds (S58, S59): a merge conflict below the fix-step
// cap adds a fix step and waits for it; at the cap the requirement is held for the
// rescuer instead, and no further fix step is added.
func TestMergeConflictAtFixCapHolds(t *testing.T) {
	e := newEnv(t)
	e.req("R-t-1")
	integ := e.step("R-t-1", model.StepIntegrate, model.StateRunning, model.StageMerge)
	out := e.transition(integ, Event{Name: "merge_conflict", Detail: "422 merge conflict"})
	wantRow(t, out.RowID, "S58")
	wantInfo(t, e.info(integ), "waiting", "merge", "fix")
	if n := e.reqCounter("R-t-1", "fix_steps"); n != 1 {
		t.Fatalf("fix_steps = %d, want 1", n)
	}

	e.exec(`UPDATE requirements SET req_counters = '{"fix_steps": 3}' WHERE id = 'R-t-1'`) // test setup only
	e.exec(`UPDATE steps SET state = 'running', reason = NULL WHERE id = ?`, integ)        // test setup only
	out = e.transition(integ, Event{Name: "merge_conflict", Detail: "422 merge conflict"})
	wantRow(t, out.RowID, "S59")
	if e.hold("R-t-1") != "rescue" {
		t.Errorf("hold = %s, want rescue", e.hold("R-t-1"))
	}
	if i := e.info(integ); i.State != "waiting" || i.Reason != "hold" {
		t.Errorf("step is %s/%s, want waiting/hold", i.State, i.Reason)
	}
	if n := e.reqCounter("R-t-1", "fix_steps"); n != 3 {
		t.Errorf("fix_steps = %d, want 3: no fix step is added at the cap", n)
	}
}
