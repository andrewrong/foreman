package sched

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// test:usage-limit-pauses-without-infra (D-173): a session that exits at once
// on the model usage limit leaves no result. It is not infra: the step's infra
// counter stays 0, no hold and no ask appear, the Run goes back to pending
// instead of being ended, and once the pause is over the same Run starts again
// and the step finishes.
func TestUsageLimitPausesWithoutInfra(t *testing.T) {
	w := newTestWorld(t)
	ctx := context.Background()
	if _, err := w.submit(); err != nil {
		t.Fatal(err)
	}
	w.until(t, "the coder session runs", func(smSnap) bool { return len(w.liveDirs()) == 1 })
	dir := w.liveDirs()[0]
	runID := filepath.Base(dir)
	w.procs[dir].alive = false // the process exited with code 1 within a second
	w.limitDirs[dir] = true
	if _, err := w.s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if w.limitHits != 1 {
		t.Fatalf("the limit was reported %d times, want 1", w.limitHits)
	}
	check := func(when string) smSnap { return assertNoQuotaDamage(t, w, when) }
	sn := check("after the limit")
	for _, r := range sn.runs {
		if r.id == runID && r.status != "pending" {
			t.Errorf("Run %s is %s, want pending (paused)", runID, r.status)
		}
	}
	launches := w.launches
	delete(w.limitDirs, dir)
	for i := 0; i < 5; i++ { // paused: nothing starts
		w.clk.Advance(5 * time.Minute)
		if _, err := w.s.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	check("during the pause")
	if w.launches != launches {
		t.Fatalf("a session started during the pause (%d launches)", w.launches-launches)
	}
	w.clk.Advance(time.Hour)
	w.until(t, "the requirement finishes after the pause", stepIs("integrate", "done"))
	if w.launches <= launches {
		t.Error("the Run was never started again")
	}
	sn, err := w.snap()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range sn.runs {
		if r.id == runID && r.status == "failed" {
			t.Errorf("Run %s failed", runID)
		}
	}
}

// assertNoQuotaDamage checks that the limit left no infra count, hold or ask.
func assertNoQuotaDamage(t *testing.T, w *smWorld, when string) smSnap {
	t.Helper()
	sn, err := w.snap()
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range sn.steps {
		if st.counters["infra"] != 0 || st.state != "running" {
			t.Errorf("%s: step %s with infra=%d", when, st.config(), st.counters["infra"])
		}
	}
	for id, v := range sn.reqs {
		if v != "submitted/none" {
			t.Errorf("%s: requirement %s is %s", when, id, v)
		}
	}
	if len(sn.asks) != 0 {
		t.Errorf("%s: asks %v", when, sn.asks)
	}
	return sn
}
