package sched

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// roleRuns returns the status of every Run of role in the snapshot.
func roleRuns(sn smSnap, role string) []string {
	var out []string
	for _, r := range sn.runs {
		if r.role == role {
			out = append(out, r.status)
		}
	}
	return out
}

// test:halted-scheduler-starts-no-planner-or-rescuer-session (D-173, D-148,
// D-189): while the scheduler is halted (quota pause, drain or breaker) the
// planner and rescuer Runs that dispatch now orders among the steps start no
// session; they stay pending and start once the halt lifts.
func TestHaltedSchedulerStartsNoPlannerOrRescuerSession(t *testing.T) {
	t.Run("planner", func(t *testing.T) { haltedRoleStartsNothing(t, "planner", "replan_trigger") })
	t.Run("rescuer", func(t *testing.T) { haltedRoleStartsNothing(t, "rescuer", "rescue_trigger") })
}

// roleHasStatus reports whether a Run of role has the given status.
func roleHasStatus(sn smSnap, role, status string) bool {
	for _, st := range roleRuns(sn, role) {
		if st == status {
			return true
		}
	}
	return false
}

func haltedRoleStartsNothing(t *testing.T, role, trigger string) {
	w := newTestWorld(t)
	ctx := context.Background()
	id, err := w.submit()
	if err != nil {
		t.Fatal(err)
	}
	w.until(t, "the coder session runs", func(smSnap) bool { return len(w.liveDirs()) == 1 })
	if _, err := w.s.d.Engine.TransitionReq(ctx, w.stores.Work, id, state.Event{Name: trigger, Detail: "test"}); err != nil {
		t.Fatal(err)
	}
	for _, dir := range w.liveDirs() { // the coder session ends: the Run waits only for a slot
		w.finish[filepath.Base(dir)] = model.Event{Name: model.EventRunOK, Head: "h"}
		w.procs[dir].alive = false
	}
	w.s.d.Halted = func() bool { return true }
	for range 8 {
		if _, err := w.s.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	sn, err := w.snap()
	if err != nil {
		t.Fatal(err)
	}
	if !roleHasStatus(sn, role, "pending") || roleHasStatus(sn, role, "running") || len(w.liveDirs()) != 0 {
		t.Fatalf("halted: %s Runs %v, %d live sessions, want pending and none", role, roleRuns(sn, role), len(w.liveDirs()))
	}
	w.s.d.Halted = nil
	w.until(t, "the "+role+" session starts after the halt", func(sn smSnap) bool { return roleHasStatus(sn, role, "running") })
}
