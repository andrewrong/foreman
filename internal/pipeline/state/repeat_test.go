package state

import (
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// D-138 1: the same failure signature (check name + first failure reason,
// digits and commit hashes stripped) a second time in a requirement does not
// dispatch another code step; it goes to rescue.
func TestRepeatFailureGoesToRescue(t *testing.T) {
	t.Run("check", func(t *testing.T) {
		e := newEnv(t)
		e.req("R-t-20")
		st := e.step("R-t-20", model.StepBuild, model.StateRunning, model.StageCheck)
		first := Event{Name: "check_fail", FailingTests: []string{"pr.body"}, LogTail: "pr body lacks Contracts line (commit abcdef1234, run 17)"}
		again := Event{Name: "check_fail", FailingTests: []string{"pr.body"}, LogTail: "pr body lacks Contracts line (commit 9f8e7d6c5b, run 18)"}
		wantRow(t, e.transition(st, first).RowID, "S50")
		wantInfo(t, e.info(st), "queued", "code", "")
		e.exec(`UPDATE steps SET state = 'running', stage = 'check' WHERE id = ?`, st) // the code step and its dispatch, skipped
		out := e.transition(st, again)
		wantRow(t, out.RowID, "S50b+esc")
		wantInfo(t, e.info(st), "waiting", "check", "rescue")
		rs := e.runs()
		if last := rs[len(rs)-1]; last.Role != "rescuer" {
			t.Errorf("last Run is %q, want the rescuer", last.Role)
		}
	})
	t.Run("different reason is not a repeat", func(t *testing.T) {
		e := newEnv(t)
		e.req("R-t-21")
		st := e.step("R-t-21", model.StepBuild, model.StateRunning, model.StageCheck)
		wantRow(t, e.transition(st, Event{Name: "check_fail", FailingTests: []string{"TestA"}, LogTail: "boom"}).RowID, "S50")
		e.exec(`UPDATE steps SET state = 'running', stage = 'check' WHERE id = ?`, st)
		wantRow(t, e.transition(st, Event{Name: "check_fail", FailingTests: []string{"TestA"}, LogTail: "different failure"}).RowID, "S50")
	})
	t.Run("different failing commands behind one L0 header are not a repeat", func(t *testing.T) {
		e := newEnv(t)
		e.req("R-t-23")
		st := e.step("R-t-23", model.StepBuild, model.StateRunning, model.StageCheck)
		const header = "# l0 go .: 3 changed file(s)\n# l0 python pyside: untouched\n"
		vet := Event{Name: "check_fail", LogTail: header + "$ go vet ./...\n$ test -s AGENTS.md\nexit status 1\n"}
		ratchet := Event{Name: "check_fail", LogTail: header + "$ go vet ./...\n$ go run ./scripts/ratchet\nratchet: no base revision: pass --base\nexit status 2\n"}
		wantRow(t, e.transition(st, vet).RowID, "S50")
		e.exec(`UPDATE steps SET state = 'running', stage = 'check' WHERE id = ?`, st)
		wantRow(t, e.transition(st, ratchet).RowID, "S50") // another command: not a repeat
		e.exec(`UPDATE steps SET state = 'running', stage = 'check' WHERE id = ?`, st)
		wantRow(t, e.transition(st, ratchet).RowID, "S50b+esc") // the same one again is
	})
	t.Run("l1", func(t *testing.T) {
		e := newEnv(t)
		e.req("R-t-22")
		integ := e.step("R-t-22", model.StepIntegrate, model.StateWaiting, model.StageCheck,
			func(s *model.Step) { s.Reason = "ci" })
		fail := Event{Name: "l1_fail", FailingTests: []string{"pr.body_must_match"}, LogTail: "missing line Contracts: at 12"}
		wantRow(t, e.transition(integ, fail).RowID, "S31")
		e.exec(`UPDATE steps SET state = 'waiting', stage = 'check', reason = 'ci' WHERE id = ?`, integ) // the fix step finished
		wantRow(t, e.transition(integ, fail).RowID, "S31b")
		if h := e.hold("R-t-22"); h != HoldRescue {
			t.Errorf("hold = %q, want rescue", h)
		}
	})
}
