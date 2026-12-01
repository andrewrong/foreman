package sched

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// plannerInFlight drives a requirement into hold=replan with its planner
// session running, and returns the planner Run's id.
func plannerInFlight(t *testing.T, w *smWorld) (reqID, runID string) {
	return roleInFlight(t, w, "replan_trigger", "planner")
}

// roleInFlight fires trigger on a requirement whose coder session runs and
// ticks until a Run of role is running.
func roleInFlight(t *testing.T, w *smWorld, trigger, role string) (reqID, runID string) {
	t.Helper()
	ctx := context.Background()
	id, err := w.submit()
	if err != nil {
		t.Fatal(err)
	}
	w.until(t, "the coder session runs", func(sn smSnap) bool { return len(w.liveDirs()) == 1 })
	if _, err := w.s.d.Engine.TransitionReq(ctx, w.stores.Work, id, state.Event{Name: trigger, Detail: "test"}); err != nil {
		t.Fatal(err)
	}
	for _, dir := range w.liveDirs() { // the coder session finishes: the drain that the planner waits for
		w.finish[filepath.Base(dir)] = model.Event{Name: model.EventRunOK, Head: "h"}
		w.procs[dir].alive = false
	}
	for i := 0; i < 20; i++ {
		if _, err := w.s.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		sn, err := w.snap()
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range sn.runs {
			if r.role == role && r.status == "running" {
				return id, r.id
			}
		}
	}
	sn, _ := w.snap()
	t.Fatalf("the %s session never started: runs %v reqs %v steps %v", role, sn.runs, sn.reqs, sn.steps)
	return "", ""
}

// test:planner-run-ends-with-its-hold: a requirement whose hold leaves replan
// while its planner Run is in flight (rescue_trigger H06, owner_trigger H13,
// foreman_trigger H26) must not keep the planner Run, its process or its
// session lease: the Run is killed and reclaimed by the next Tick, and a later
// replan starts a single new planner Run (D-172).
func TestPlannerRunEndsWithItsHold(t *testing.T) {
	for _, trigger := range []string{"rescue_trigger", "owner_trigger", "foreman_trigger"} {
		t.Run(trigger, func(t *testing.T) {
			w := newTestWorld(t)
			ctx := context.Background()
			id, runID := plannerInFlight(t, w)
			if _, err := w.s.d.Engine.TransitionReq(ctx, w.stores.Work, id, state.Event{Name: trigger, Detail: "test"}); err != nil {
				t.Fatal(err)
			}
			if _, err := w.s.Tick(ctx); err != nil {
				t.Fatal(err)
			}
			sn, err := w.snap()
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range sn.runs {
				if r.id == runID && r.status != "killed" {
					t.Errorf("planner Run %s is %s after hold left replan (requirement %s)", runID, r.status, sn.reqs[id])
				}
			}
			if p := w.procs[filepath.Join(w.home, "runs", runID)]; p != nil && p.alive {
				t.Errorf("the planner process of %s still lives", runID)
			}
			if bad := w.checkLeases(sn); len(bad) > 0 {
				t.Errorf("leases: %v", bad)
			}
		})
	}
}

// test:orphan-planner-run-is-reclaimed: a planner Run left live by a crash
// between planner_ok and the end of its Run, or a hold that moved on (the requirement is no longer in replan) with the
// daemon restarted before the Run was noticed, is killed and its lease settled by the next
// Tick, also after a restart (D-172).
func TestOrphanPlannerRunIsReclaimed(t *testing.T) {
	w := newTestWorld(t)
	ctx := context.Background()
	id, runID := plannerInFlight(t, w)
	if _, err := w.s.d.Engine.TransitionReq(ctx, w.stores.Work, id, state.Event{Name: "owner_trigger", Detail: "test"}); err != nil {
		t.Fatal(err)
	}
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
	for _, r := range sn.runs {
		if r.id == runID && r.status != "killed" {
			t.Errorf("planner Run %s is %s although its requirement left replan", runID, r.status)
		}
	}
	if p := w.procs[filepath.Join(w.home, "runs", runID)]; p != nil && p.alive {
		t.Errorf("the planner process of %s still lives", runID)
	}
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	if len(w.s.leases) != 0 {
		t.Errorf("leases left: %d", len(w.s.leases))
	}
}

// test:orphan-rescuer-run-is-reclaimed: the requirement-level rescuer Run of a
// requirement whose hold moved from rescue to owner or foreman is reclaimed
// like an orphan planner Run (D-172).
func TestOrphanRescuerRunIsReclaimed(t *testing.T) {
	for _, trigger := range []string{"owner_trigger", "foreman_trigger"} {
		t.Run(trigger, func(t *testing.T) {
			w := newTestWorld(t)
			ctx := context.Background()
			id, runID := roleInFlight(t, w, "rescue_trigger", "rescuer")
			if _, err := w.s.d.Engine.TransitionReq(ctx, w.stores.Work, id, state.Event{Name: trigger, Detail: "test"}); err != nil {
				t.Fatal(err)
			}
			if _, err := w.s.Tick(ctx); err != nil {
				t.Fatal(err)
			}
			sn, err := w.snap()
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range sn.runs {
				if r.id == runID && r.status != "killed" {
					t.Errorf("rescuer Run %s is %s after hold left rescue (requirement %s)", runID, r.status, sn.reqs[id])
				}
			}
			if bad := w.checkLeases(sn); len(bad) > 0 {
				t.Errorf("leases: %v", bad)
			}
		})
	}
}
