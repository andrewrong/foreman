package sched

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// submitAfter puts a draft of the given size with prerequisites into the inbox.
func (w *smWorld) submitAfter(t *testing.T, size string, after ...string) string {
	t.Helper()
	w.nextReq++
	id := fmt.Sprintf("R-a-%d", w.nextReq)
	d := inboxDraft(id, size)
	d["after"] = model.AfterOf(after)
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	dir := lifecycle.InboxDir(w.home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return id
}

func (w *smWorld) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	err := w.stores.Work.Read(context.Background(), func(tx *sql.Tx) error { return tx.QueryRow(q, args...).Scan(&n) })
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (w *smWorld) merged(t *testing.T, id string) bool {
	return w.count(t, `SELECT COUNT(*) FROM pull_requests WHERE req_id = ? AND state = 'merged'`, id) == 1
}

// test:req-after-blocks-until-merged (D-188): a requirement that lists an
// unmerged prerequisite starts no session and no L0 while the prerequisite is
// open (its step waits with reason deps); once the prerequisite is merged it is
// released by itself and runs to merge.
func TestReqAfterBlocksUntilMerged(t *testing.T) {
	w := newTestWorld(t)
	first := w.submitAfter(t, "s")
	second := w.submitAfter(t, "s", first)
	sawWaiting := false
	for i := 0; i < 80 && !w.merged(t, first); i++ {
		sn := w.step(t)
		if w.merged(t, first) {
			break
		}
		if st, ok := sn.steps[second+"/S1"]; ok {
			sawWaiting = sawWaiting || (st.state == "waiting" && st.reason == "deps")
			if st.state != "waiting" || st.reason != "deps" {
				t.Fatalf("dependent step is %s while %s is not merged", st.config(), first)
			}
		}
		if n := w.count(t, `SELECT COUNT(*) FROM runs WHERE req_id = ?`, second); n != 0 {
			t.Fatalf("dependent has %d Runs before its prerequisite merged", n)
		}
	}
	if !w.merged(t, first) || !sawWaiting {
		t.Fatalf("prerequisite merged=%v, dependent seen waiting(deps)=%v", w.merged(t, first), sawWaiting)
	}
	w.until(t, "the dependent is merged", func(sn smSnap) bool { return w.merged(t, second) })
}

// test:req-after-defers-planning (D-188): a size m requirement with an
// unmerged prerequisite gets no planner Run and no hold until the prerequisite
// is merged (so the plan sees the new main); then the planner Run appears.
func TestReqAfterDefersPlanning(t *testing.T) {
	w := newTestWorld(t)
	first := w.submitAfter(t, "s")
	second := w.submitAfter(t, "m", first)
	planners := func() int { // D-220: the one coder Run is what must wait
		return w.count(t, `SELECT COUNT(*) FROM runs WHERE req_id = ? AND role = 'coder'`, second)
	}
	for i := 0; i < 80 && !w.merged(t, first); i++ {
		w.step(t)
		if !w.merged(t, first) && (planners() != 0 || w.count(t, `SELECT COUNT(*) FROM requirements WHERE id = ? AND hold <> 'none'`, second) != 0) {
			t.Fatalf("%s started before %s merged", second, first)
		}
	}
	if !w.merged(t, first) {
		t.Fatal("the prerequisite never merged")
	}
	w.until(t, "the coder Run exists", func(smSnap) bool { return planners() > 0 })
}

// test:req-after-prereq-inherits-waiter-priority (D-188): a prerequisite is no
// lower than the requirements waiting for it, transitively, and stays as it was
// once nobody waits (a P3 prerequisite of a P0 waiter ranks P0; the chain
// carries it to the first link).
func TestReqAfterPrereqInheritsWaiterPriority(t *testing.T) {
	w := newTestWorld(t)
	low := w.submitPrio(t, "P3")
	mid := w.submitPrio(t, "P3", low)
	w.submitPrio(t, "P0", mid)
	w.step(t) // takes the drafts in
	w.step(t) // the floors are recomputed at the start of a Tick
	for _, id := range []string{low, mid} {
		if got := w.s.effLevel(id, "P3", time.Time{}); got != 0 {
			t.Errorf("%s ranks level %d while a P0 requirement waits for it, want 0", id, got)
		}
	}
	if got := w.s.effLevel("R-a-99", "P3", time.Time{}); got != 3 {
		t.Errorf("an unrelated P3 requirement ranks level %d, want 3", got)
	}
}

// test:req-after-rm-releases-wait (D-188): removing the edge while the
// prerequisite is still open lets the dependent start at once; the prerequisite
// is not touched.
func TestReqAfterRmReleasesWait(t *testing.T) {
	w := newTestWorld(t)
	first := w.submitAfter(t, "s")
	second := w.submitAfter(t, "s", first)
	w.step(t)
	w.step(t)
	if w.merged(t, first) {
		t.Fatal("the prerequisite merged before the edge was removed; the check proves nothing")
	}
	if _, err := w.s.Drafts().RemoveAfter(context.Background(), second, []string{first}); err != nil {
		t.Fatal(err)
	}
	w.until(t, "the dependent is no longer waiting for the prerequisite", func(sn smSnap) bool {
		st, ok := sn.steps[second+"/S1"]
		return ok && !(st.state == "waiting" && st.reason == "deps")
	})
	if w.merged(t, first) {
		return
	}
	w.until(t, "the dependent is merged", func(smSnap) bool { return w.merged(t, second) })
}

// test:req-after-survives-restart (D-188): the wait is stored, not remembered:
// after a daemon restart the dependent still waits for the unmerged
// prerequisite, starts nothing, and runs to merge once the prerequisite does.
func TestReqAfterSurvivesRestart(t *testing.T) {
	w := newTestWorld(t)
	first := w.submitAfter(t, "s")
	second := w.submitAfter(t, "s", first)
	w.step(t)
	w.step(t)
	if err := w.restart(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 80 && !w.merged(t, first); i++ {
		sn := w.step(t)
		if w.merged(t, first) {
			break
		}
		if st, ok := sn.steps[second+"/S1"]; ok && (st.state != "waiting" || st.reason != "deps") {
			t.Fatalf("after a restart the dependent is %s while %s is not merged", st.config(), first)
		}
		if n := w.count(t, `SELECT COUNT(*) FROM runs WHERE req_id = ?`, second); n != 0 {
			t.Fatalf("after a restart the dependent has %d Runs before its prerequisite merged", n)
		}
	}
	if !w.merged(t, first) {
		t.Fatal("the prerequisite never merged")
	}
	w.until(t, "the dependent is merged", func(smSnap) bool { return w.merged(t, second) })
}

// test:req-after-dropped-prereq-asks-once (D-188): when a prerequisite is
// dropped the dependent is held at the owner with one ask however many Ticks
// pass and starts nothing; answering resume stops the waiting and the
// dependent runs, with no second ask.
func TestReqAfterDroppedPrereqAsksOnce(t *testing.T) {
	w := newTestWorld(t)
	ctx := context.Background()
	first := w.submitAfter(t, "s")
	second := w.submitAfter(t, "s", first)
	w.step(t)
	if _, err := w.s.d.Engine.TransitionReq(ctx, w.stores.Work, first, state.Event{Name: "owner_drop", DropReason: "test"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		w.step(t)
	}
	asks := func() int { return w.count(t, `SELECT COUNT(*) FROM asks WHERE req_id = ?`, second) }
	if asks() != 1 || w.count(t, `SELECT COUNT(*) FROM requirements WHERE id = ? AND hold = 'owner'`, second) != 1 {
		t.Fatalf("asks=%d, want exactly one with hold=owner", asks())
	}
	if n := w.count(t, `SELECT COUNT(*) FROM runs WHERE req_id = ?`, second); n != 0 {
		t.Fatalf("dependent started %d Runs while held", n)
	}
	if _, err := w.s.d.Engine.TransitionReq(ctx, w.stores.Work, second, state.Event{Name: "owner_answer", Answer: "resume"}); err != nil {
		t.Fatal(err)
	}
	w.until(t, "the dependent is merged", func(smSnap) bool { return w.merged(t, second) })
	if asks() != 1 {
		t.Errorf("asks=%d after resume, want still 1", asks())
	}
}

// test:req-after-hold-ended-without-resume-keeps-edge (D-188): the hold of the
// dropped-prerequisite ask ends some other way than the answer resume (a
// retry); the edge is not dropped silently, the owner is asked again, and the
// requirement starts nothing until resume.
func TestReqAfterHoldEndedWithoutResumeKeepsEdge(t *testing.T) {
	w := newTestWorld(t)
	ctx := context.Background()
	first := w.submitAfter(t, "s")
	second := w.submitAfter(t, "s", first)
	w.step(t)
	if _, err := w.s.d.Engine.TransitionReq(ctx, w.stores.Work, first, state.Event{Name: "owner_drop", DropReason: "test"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		w.step(t)
	}
	if _, err := w.s.d.Engine.TransitionReq(ctx, w.stores.Work, second, state.Event{Name: "owner_retry"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		w.step(t)
	}
	if n := w.count(t, `SELECT COUNT(*) FROM runs WHERE req_id = ?`, second); n != 0 {
		t.Fatalf("the requirement started %d Runs without the owner resuming", n)
	}
	if n := w.count(t, `SELECT COUNT(*) FROM requirements WHERE id = ? AND hold = 'owner' AND after <> '[]'`, second); n != 1 {
		t.Fatal("the edge was dropped or the owner was not asked again")
	}
	if _, err := w.s.d.Engine.TransitionReq(ctx, w.stores.Work, second, state.Event{Name: "owner_answer", Answer: "resume"}); err != nil {
		t.Fatal(err)
	}
	w.until(t, "the requirement is merged", func(smSnap) bool { return w.merged(t, second) })
}

// test:req-after-two-dropped-prereqs-asked-each (D-188): a requirement whose two
// prerequisites were both dropped is asked about each of them, one ask at a
// time, across a restart; it starts only after the owner resumed both, and the
// second prerequisite is never given up without being asked.
func TestReqAfterTwoDroppedPrereqsAskedEach(t *testing.T) {
	w := newTestWorld(t)
	ctx := context.Background()
	p1 := w.submitAfter(t, "s")
	p2 := w.submitAfter(t, "s")
	waiter := w.submitAfter(t, "s", p1, p2)
	w.step(t)
	for _, p := range []string{p1, p2} {
		if _, err := w.s.d.Engine.TransitionReq(ctx, w.stores.Work, p, state.Event{Name: "owner_drop", DropReason: "test"}); err != nil {
			t.Fatal(err)
		}
	}
	asks := func() int { return w.count(t, `SELECT COUNT(*) FROM asks WHERE req_id = ?`, waiter) }
	held := func() bool {
		return w.count(t, `SELECT COUNT(*) FROM requirements WHERE id = ? AND hold = 'owner'`, waiter) == 1
	}
	resume := func() {
		t.Helper()
		if _, err := w.s.d.Engine.TransitionReq(ctx, w.stores.Work, waiter, state.Event{Name: "owner_answer", Answer: "resume"}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 4; i++ {
		w.step(t)
	}
	if asks() != 1 || !held() {
		t.Fatalf("asks=%d held=%v, want one ask with hold=owner", asks(), held())
	}
	if err := w.restart(); err != nil {
		t.Fatal(err)
	}
	resume()
	for i := 0; i < 4; i++ {
		w.step(t)
	}
	if n := w.count(t, `SELECT COUNT(*) FROM asks WHERE req_id = ? AND what LIKE ?`, waiter, "%"+p2+"%"); n != 1 {
		t.Fatalf("%d asks name the second prerequisite %s, want one", n, p2)
	}
	if asks() != 2 || !held() {
		t.Fatalf("after the first resume asks=%d held=%v, want the second prerequisite asked too", asks(), held())
	}
	if n := w.count(t, `SELECT COUNT(*) FROM runs WHERE req_id = ?`, waiter); n != 0 {
		t.Fatalf("the requirement started %d Runs before the second answer", n)
	}
	resume()
	w.until(t, "the requirement is merged", func(smSnap) bool { return w.merged(t, waiter) })
	if asks() != 2 {
		t.Errorf("asks=%d at the end, want 2", asks())
	}
}
