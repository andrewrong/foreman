package sched

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/gate"
)

func stalledNotices(t *testing.T, w *smWorld) int {
	t.Helper()
	var n int
	err := w.stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT COUNT(*) FROM notify_queue WHERE kind = 'stalled'`).Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// test:stalled-planner-run-alerts-once (D-172): a planner Run the Gate never
// lets start (every session slot is taken) has no deadline and no S09 alert;
// after deadlines.queued_alert it gets one Chinese notice, never a second, and
// none while the daemon drains.
func TestStalledPlannerRunAlertsOnce(t *testing.T) {
	w := newTestWorld(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ { // both session slots
		dec, err := w.s.d.Gate.Acquire(ctx, gate.Demand{Items: []gate.Item{{Resource: "local/slots/session", Amount: 1}}, Priority: gate.P2})
		if err != nil || !dec.Allowed() {
			t.Fatalf("slot %d: %v %v", i, dec, err)
		}
	}
	id, err := w.submit()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.d.Engine.TransitionReq(ctx, w.stores.Work, id, state.Event{Name: "replan_trigger", Detail: "test"}); err != nil {
		t.Fatal(err)
	}
	tick := func(by time.Duration) {
		t.Helper()
		w.clk.Advance(by)
		if _, err := w.s.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	tick(time.Minute)
	sn, _ := w.snap()
	pending := false
	for _, r := range sn.runs {
		pending = pending || (r.role == "planner" && r.status == "pending")
	}
	if !pending {
		t.Fatalf("no pending planner Run: %v", sn.runs)
	}
	tick(30 * time.Minute)
	if n := stalledNotices(t, w); n != 0 {
		t.Fatalf("%d stalled notices before the alert time", n)
	}
	w.s.d.Halted = func() bool { return true }
	tick(time.Hour)
	if n := stalledNotices(t, w); n != 0 {
		t.Fatalf("%d stalled notices while draining", n)
	}
	w.s.d.Halted = nil
	for i := 0; i < 3; i++ {
		tick(time.Hour)
	}
	if n := stalledNotices(t, w); n != 1 {
		t.Errorf("%d stalled notices, want exactly 1", n)
	}
}

// test:stalled-requirement-alerts-once (D-172): a requirement whose steps all
// ended while its pull request is not merged and hold is none (derived phase
// stalled) gets one notice once it has been seen so for the alert time.
func TestStalledRequirementAlertsOnce(t *testing.T) {
	w := newTestWorld(t)
	ctx := context.Background()
	if _, err := w.submit(); err != nil {
		t.Fatal(err)
	}
	w.until(t, "the requirement is merged", integrateDone)
	err := w.stores.Work.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE pull_requests SET state = 'open'`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	tick := func(by time.Duration) {
		t.Helper()
		w.clk.Advance(by)
		if _, err := w.s.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	tick(time.Minute)
	tick(30 * time.Minute)
	if n := stalledNotices(t, w); n != 0 {
		t.Fatalf("%d stalled notices before the alert time", n)
	}
	for i := 0; i < 3; i++ {
		tick(time.Hour)
	}
	if n := stalledNotices(t, w); n != 1 {
		t.Errorf("%d stalled notices, want exactly 1", n)
	}
}

// test:finished-requirement-is-not-stalled (D-172): a requirement whose pull
// request merged never turns stalled however long it sits.
func TestFinishedRequirementIsNotStalled(t *testing.T) {
	w := newTestWorld(t)
	ctx := context.Background()
	if _, err := w.submit(); err != nil {
		t.Fatal(err)
	}
	w.until(t, "the requirement is merged", integrateDone)
	for i := 0; i < 5; i++ {
		w.clk.Advance(2 * time.Hour)
		if _, err := w.s.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := stalledNotices(t, w); n != 0 {
		t.Errorf("%d stalled notices for a merged requirement", n)
	}
}

// integrateDone: the integrate step exists and every step is done.
func integrateDone(sn smSnap) bool {
	ok := false
	for _, st := range sn.steps {
		if st.state != "done" {
			return false
		}
		ok = ok || st.typ == "integrate"
	}
	return ok
}
