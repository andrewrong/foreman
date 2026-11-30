package state

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:rescue-retry-after-l1-makes-fix-step (D-156): an L1 failure that went
// to rescue and was answered "retry" does not put the integrate step back to
// watch the same head; a fix step carries the rescuer's guidance and the open
// check finding, and the integrate step waits for it.
func TestRescueRetryAfterL1MakesFixStep(t *testing.T) {
	e := newEnv(t)
	e.req("R-t-40")
	integ := e.step("R-t-40", model.StepIntegrate, model.StateWaiting, model.StageCheck, func(s *model.Step) { s.Reason = "ci" })
	fail := Event{Name: "l1_fail", FailingTests: []string{"lint.ratchet"}, LogTail: "ratchet: file too long"}
	wantRow(t, e.transition(integ, fail).RowID, "S31")
	e.exec(`UPDATE steps SET state = 'done' WHERE type = 'fix'`) // the first fix step finished without changing the verdict
	e.exec(`UPDATE steps SET state = 'waiting', stage = 'check', reason = 'ci' WHERE id = ?`, integ)
	wantRow(t, e.transition(integ, fail).RowID, "S31b")
	if h := e.hold("R-t-40"); h != HoldRescue {
		t.Fatalf("hold = %q, want rescue", h)
	}
	before := e.reqCounter("R-t-40", "fix_steps")

	out := e.transitionReq("R-t-40", Event{Name: "rescue_decision", Decision: "retry", Guidance: "the ratchet counts lines, split the file"})
	wantRow(t, out.RowID, "H07")
	wantInfo(t, e.info(integ), "waiting", "check", "fix")
	var id, goal, guidance, acceptance string
	e.read(`SELECT id, goal, guidance, acceptance FROM steps WHERE fix_for = ? AND state = 'queued'`, []any{integ}, &id, &goal, &guidance, &acceptance)
	if guidance != "the ratchet counts lines, split the file" || !strings.Contains(goal, "ratchet") || !strings.Contains(acceptance, "F") {
		t.Errorf("fix step %s: goal %q guidance %q acceptance %q", id, goal, guidance, acceptance)
	}
	if got := e.reqCounter("R-t-40", "fix_steps"); got != min(before, 2)+1 {
		t.Errorf("fix_steps = %d (was %d), want the grant plus the new fix step", got, before)
	}
}

// A held integrate step with no open check finding (the rescue was about
// something else) is released as before, with no fix step.
func TestRescueRetryWithoutL1FailureReleases(t *testing.T) {
	e := newEnv(t)
	e.req("R-t-41")
	integ := e.step("R-t-41", model.StepIntegrate, model.StateWaiting, model.StageCheck, func(s *model.Step) { s.Reason = "ci" })
	e.transition(integ, Event{Name: "l1_fail", FailingTests: []string{"x"}, LogTail: "boom"})
	e.exec(`DELETE FROM findings`)
	e.exec(`UPDATE steps SET state = 'done' WHERE type = 'fix'`)
	e.exec(`UPDATE steps SET state = 'waiting', stage = 'check', reason = 'hold', resume_stage = 'check' WHERE id = ?`, integ)
	e.exec(`UPDATE requirements SET hold = 'rescue' WHERE id = 'R-t-41'`)
	wantRow(t, e.transitionReq("R-t-41", Event{Name: "rescue_decision", Decision: "retry", Guidance: "try again"}).RowID, "H07")
	wantInfo(t, e.info(integ), "queued", "check", "")
	if n := e.count(`SELECT COUNT(*) FROM steps WHERE fix_for = ? AND state = 'queued'`, integ); n != 0 {
		t.Errorf("%d fix steps created without an L1 failure", n)
	}
}
