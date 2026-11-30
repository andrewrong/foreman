package state

import (
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:fix-step-skips-review-before-integrate-review (D-162): the check of a
// fix step that the integrate review follows (single_step many) ends the step
// (S41f) without a review of its own; the integrate step then goes through
// check to the review of the whole pull request (S35, S30). A build step still
// goes to its own review (S41), and so does a fix step when no integrate review
// would follow (S41g).
func TestFixStepSkipsReviewBeforeIntegrateReview(t *testing.T) {
	e := newEnv(t)
	e.req("R-t-70")
	integ := e.step("R-t-70", model.StepIntegrate, model.StateWaiting, model.StageCheck, func(s *model.Step) { s.Reason = "ci" })
	wantRow(t, e.transition(integ, Event{Name: "l1_fail", FailingTests: []string{"lint.x"}, LogTail: "x"}).RowID, "S31")
	var fix string
	e.read(`SELECT id FROM steps WHERE fix_for = ?`, []any{integ}, &fix)
	e.exec(`UPDATE steps SET state = 'running', stage = 'check' WHERE id = ?`, fix)
	out := e.transition(fix, Event{Name: "check_pass", SingleStep: "many"})
	wantRow(t, out.RowID, "S41f")
	wantInfo(t, e.info(fix), "done", "check", "")
	if n := e.count(`SELECT COUNT(*) FROM runs WHERE step_id = ? AND role = 'reviewer'`, fix); n != 0 {
		t.Errorf("the fix step got %d reviewer Runs", n)
	}
	wantRow(t, e.transition(integ, Event{Name: "fix_done"}).RowID, "S35")
	wantInfo(t, e.info(integ), "queued", "check", "")
	e.exec(`UPDATE steps SET state = 'waiting', stage = 'check', reason = 'ci' WHERE id = ?`, integ)
	wantRow(t, e.transition(integ, Event{Name: "l1_pass", SingleStep: "many"}).RowID, "S30")
	wantInfo(t, e.info(integ), "queued", "review", "")

	build := e.step("R-t-70", model.StepBuild, model.StateRunning, model.StageCheck)
	wantRow(t, e.transition(build, Event{Name: "check_pass", SingleStep: "many"}).RowID, "S41")
	wantInfo(t, e.info(build), "queued", "review", "")
	again := e.step("R-t-70", model.StepFix, model.StateRunning, model.StageCheck)
	wantRow(t, e.transition(again, Event{Name: "check_pass", SingleStep: "one"}).RowID, "S41g")
	wantInfo(t, e.info(again), "queued", "review", "")
}

// test:fix-step-merge-conflict-goes-to-coder (D-162): a real merge-back
// conflict found by the check of a fix step is handled like one found by a
// review (S54c): back to the coder with the conflict, counted in merge_conflict.
func TestFixStepMergeConflictGoesToCoder(t *testing.T) {
	e := newEnv(t)
	e.req("R-t-71")
	fix := e.step("R-t-71", model.StepFix, model.StateRunning, model.StageCheck)
	ev := Event{Name: "merge_back_conflict", FailingTests: []string{"merge-back conflict"}, LogTail: "conflict in a.go"}
	wantRow(t, e.transition(fix, ev).RowID, "S54c")
	wantInfo(t, e.info(fix), "queued", "code", "")
	if n := e.info(fix).Counters["merge_conflict"]; n != 1 {
		t.Errorf("merge_conflict = %d, want 1", n)
	}
}
