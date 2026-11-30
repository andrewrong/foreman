package sched

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:rescuer-lease-survives-restart (found by the random test, D-163):
// recover.Startup re-adopts the reservation of every live Run and hands the
// leases over by step id, but a rescuer Run of a waiting(rescue) step keeps its
// lease under the run id (sched.sessionLease). After a restart the adopted
// lease was never found, a second one was taken, and the first held a session
// slot until the next restart; with every slot leaked the rescuer waited for a
// lease forever. The rescuer's lease is now adopted under the run id. Minimal
// sequence: two identical L0 failures (the second goes to the rescuer); the
// rescuer session runs; it ends; the daemon restarts; Tick.
func TestRescuerLeaseSurvivesRestart(t *testing.T) {
	w := newTestWorld(t)
	ctx := context.Background()
	if _, err := w.submit(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		w.push("check", evShot(model.Event{Name: model.EventCheckFail, Head: "h", FailingTests: []string{"TestMin"},
			LogTail: "--- FAIL: TestMin\nboom"}, "code"))
	}
	w.until(t, "the step waits for the rescuer", stepIs("build", "waiting/check/rescue"))
	w.until(t, "the rescuer session runs", func(smSnap) bool { return len(w.liveDirs()) == 1 })
	dir := w.liveDirs()[0]
	w.procs[dir].alive = false
	w.finish[filepath.Base(dir)] = model.Event{Name: model.EventRescueDecision, Decision: "drop_step"}
	if err := w.restart(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	sn, err := w.snap()
	if err != nil {
		t.Fatal(err)
	}
	if st := sn.steps["R-a-1/S1"]; st.state != "dropped" {
		t.Errorf("the step is %s after the rescuer decided to drop it", st.config())
	}
	if bad := w.checkLeases(sn); len(bad) > 0 {
		t.Errorf("leases after the restart: %v", bad)
	}
}
