package state

import (
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// D-141 2: the first silent session of a step is started again, as a new Run;
// the second goes to the rescuer, which may grant one more.
func TestSecondSilentSessionGoesToRescue(t *testing.T) {
	e := newEnv(t)
	e.req("R-t-41")
	st := e.step("R-t-41", model.StepBuild, model.StateRunning, model.StageCode)

	out := e.transition(st, Event{Name: "session_silent", Detail: "previous attempt went silent after assistant tool_use Bash"})
	wantRow(t, out.RowID, "S84")
	wantInfo(t, e.info(st), "queued", "code", "")
	if n := e.info(st).Counters["silent"]; n != 1 {
		t.Fatalf("silent counter = %d after the first silence, want 1", n)
	}
	runsAfterFirst := len(e.runs())

	wantRow(t, e.transition(st, dispatchOK()).RowID, "S04")
	if got := len(e.runs()); got != runsAfterFirst+1 {
		t.Fatalf("%d runs after the redispatch, want %d: the step gets a new Run", got, runsAfterFirst+1)
	}
	out = e.transition(st, Event{Name: "session_silent", Detail: "previous attempt went silent after assistant text"})
	wantRow(t, out.RowID, "S85+esc")
	wantInfo(t, e.info(st), "waiting", "code", "rescue")
	var rescuers int
	for _, r := range e.runs() {
		if r.Role == "rescuer" {
			rescuers++
		}
	}
	if rescuers != 1 {
		t.Fatalf("%d rescuer Runs, want one for the second silence", rescuers)
	}
	if n := e.info(st).Counters["silent"]; n != 1 {
		t.Errorf("silent counter = %d after the escalation, want it to stay at its cap 1", n)
	}

	// The rescuer says retry: the step may go silent once more before it is
	// escalated again (grant_one).
	out = e.transition(st, Event{Name: "rescue_decision", Decision: "retry", Guidance: "split the test run"})
	wantRow(t, out.RowID, "S21")
	if n := e.info(st).Counters["silent"]; n != 0 {
		t.Errorf("silent counter = %d after rescuer retry, want 0 (grant_one)", n)
	}
}
