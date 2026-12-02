package sched

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// The scripted world, driven by hand: the happy path that the random test
// builds on, and the minimal sequences of the bugs it found (D-163).

func newTestWorld(t *testing.T) *smWorld {
	t.Helper()
	w, err := newSMWorld(t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.close)
	return w
}

// step ends every live session well, runs one Tick and moves the clock a minute.
func (w *smWorld) step(t *testing.T) smSnap {
	t.Helper()
	sn, err := w.snap()
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range w.liveDirs() {
		runID := filepath.Base(dir)
		name := model.EventRunOK
		for _, r := range sn.runs {
			if r.id == runID && r.role == "reviewer" {
				name = model.EventReviewApprove
			}
		}
		w.finish[runID] = model.Event{Name: name, Head: "head-" + runID}
		w.procs[dir].alive = false
	}
	if _, err := w.s.Tick(context.Background()); err != nil && !strings.Contains(err.Error(), "[cause=") {
		t.Fatalf("Tick: %v", err)
	}
	w.clk.Advance(time.Minute)
	if sn, err = w.snap(); err != nil {
		t.Fatal(err)
	}
	return sn
}

func (w *smWorld) until(t *testing.T, what string, cond func(smSnap) bool) smSnap {
	t.Helper()
	for i := 0; i < 60; i++ {
		if sn := w.step(t); cond(sn) {
			return sn
		}
	}
	t.Fatalf("never reached: %s", what)
	return smSnap{}
}

func stepIs(typ, config string) func(smSnap) bool {
	return func(sn smSnap) bool {
		for _, st := range sn.steps {
			if st.typ == typ && st.config() == config {
				return true
			}
		}
		return false
	}
}

func allDone(sn smSnap) bool {
	for _, st := range sn.steps {
		if st.state != "done" {
			return false
		}
	}
	return len(sn.steps) > 0
}

// test:state-machine-world-completes-requirement: with nothing injected, a
// submitted requirement goes through code, check, review, push, CI and merge to
// done, and the invariants of the random test hold at every Tick. Without this
// the random test could pass on a world that never gets anywhere.
func TestStateMachineWorldCompletesRequirement(t *testing.T) {
	w := newTestWorld(t)
	spec, err := smSpec()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.submit(); err != nil {
		t.Fatal(err)
	}
	w.until(t, "the requirement is done", func(sn smSnap) bool {
		if bad := w.checkSnap(sn, spec, true); len(bad) > 0 {
			t.Fatalf("invariants: %v", bad)
		}
		return stepIs("integrate", "done")(sn) && allDone(sn)
	})
	if w.launches != 2 || w.l0Runs != 1 || w.mergeRuns != 1 {
		t.Errorf("sessions %d, L0 runs %d, merges %d; want 2, 1, 1", w.launches, w.l0Runs, w.mergeRuns)
	}
}

// test:drain-resets-running-check-run (found by the random test, D-163): a
// check step whose first L0 attempt ended in a handler error keeps its Run
// running (S91 counts the error and retries). When a deploy drain begins while
// it waits, the Run has no process and no Tick will run its L0 until the drain
// lifts, so it must go back to pending: a running Run holds the drain up until
// its ttl. Minimal sequence: submit; ticks until the check step runs; one
// transient L0 error; drain begins; Tick.
func TestDrainResetsRunningCheckRun(t *testing.T) {
	w := newTestWorld(t)
	if _, err := w.submit(); err != nil {
		t.Fatal(err)
	}
	w.push("check", errShot(errors.New("dial tcp: connection reset by peer "+causeMark("infra")), "infra"))
	w.until(t, "the L0 failed once", func(sn smSnap) bool { return sn.steps["R-a-1/S1"].counters["tick_errors"] == 1 })
	w.drainUntil = w.clk.Now().Add(2 * time.Hour)
	if _, err := w.s.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	sn, err := w.snap()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range sn.runs {
		if r.status == "running" && !smSessionRole(r.role) {
			t.Errorf("%s Run %s is still running while the daemon drains: the drain cannot complete", r.role, r.id)
		}
	}
	if w.l0Runs != 1 {
		t.Errorf("L0 ran %d times, want only the failed attempt while the drain holds", w.l0Runs)
	}
}

// test:killed-run-is-reclaimed-without-restart (BUG-KILL, found by the random
// test, D-163, fixed by D-168): dropping a step marks its running Run killing
// (S90 kill_run); the next Tick kills the session, settles its lease and writes
// the Run killed, without a daemon restart. A second Tick changes nothing.
func TestKilledRunIsReclaimedWithoutRestart(t *testing.T) {
	w := newTestWorld(t)
	ctx := context.Background()
	if _, err := w.submit(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5 && len(w.liveDirs()) == 0; i++ {
		if _, err := w.s.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(w.liveDirs()) != 1 {
		t.Fatalf("live sessions %v, want the coder", w.liveDirs())
	}
	first := w.liveDirs()[0]
	if _, err := w.s.d.Engine.Transition(ctx, w.stores.Work, "R-a-1/S1", state.Event{Name: "drop"}); err != nil {
		t.Fatal(err)
	}
	for tick := 0; tick < 2; tick++ { // the second Tick is the idempotency check
		if _, err := w.s.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		sn, err := w.snap()
		if err != nil {
			t.Fatal(err)
		}
		if p := w.procs[first]; p != nil && p.alive {
			t.Fatalf("tick %d: the dropped step's session still runs", tick)
		}
		for _, r := range sn.runs {
			if r.id == "r1" && (r.status != "killed" || w.holdsLease(r)) {
				t.Errorf("tick %d: Run %s is %s (lease held: %v), want killed with its lease settled", tick, r.id, r.status, w.holdsLease(r))
			}
			if r.status == "killing" {
				t.Errorf("tick %d: Run %s is still killing", tick, r.id)
			}
		}
	}
}

// test:merge-retry-refreshes-stale-base-health (found by the random test, I2): a
// merge that failed once with a transient error gives its slot back (D-193) and
// keeps its Run running; when the retry comes after the base-health reading went
// stale, the Gate refuses the new lease and, with nothing polling the repository,
// the step waited for ever. The retry polls the base once per interval. Minimal
// sequence: submit; ticks until the merge step runs; one transient merge error;
// the clock moves three hours; Ticks.
func TestMergeRetryRefreshesStaleBaseHealth(t *testing.T) {
	w := newTestWorld(t)
	if _, err := w.submit(); err != nil {
		t.Fatal(err)
	}
	w.push("merge", errShot(errors.New("git: unable to create index.lock: file exists "+causeMark("infra")), "infra"))
	w.until(t, "the merge failed once", func(sn smSnap) bool { return sn.steps["R-a-1/S2"].counters["tick_errors"] == 1 })
	w.clk.Advance(3 * time.Hour)
	w.until(t, "the requirement is done", allDone)
}
