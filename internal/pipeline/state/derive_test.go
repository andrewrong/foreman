package state

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

func (e *env) derive(reqID string) Derived {
	e.t.Helper()
	d, err := e.eng.Derive(e.ctx, e.db, reqID)
	if err != nil {
		e.t.Fatalf("Derive(%s): %v", reqID, err)
	}
	return d
}

func twoOutcomes(r *model.Requirement) {
	r.Spec.Outcome = append(r.Spec.Outcome, model.Acceptance{ID: "A2", EARS: "e2", Verify: model.VerifyTest, VerifyDetail: "d", SandboxOK: true})
}

// DT-2: once every work step is terminal and the done steps cover every
// outcome, the integrate step is created, once, from the done steps; it is
// created again after a replan dropped it, and never once an integrate step
// is done.
func TestDeriveCreatesIntegrateStep(t *testing.T) {
	e := newEnv(t)
	e.req("R-d-1", twoOutcomes)
	if d := e.derive("R-d-1"); d != DerivedNone {
		t.Fatalf("a requirement without steps derived %q", d)
	}
	s1 := e.step("R-d-1", model.StepBuild, model.StateRunning, model.StageCode)
	e.step("R-d-1", model.StepBuild, model.StateQueued, model.StageCode, func(s *model.Step) {
		s.Acceptance, s.Touches, s.DependsOn = []string{"A2"}, []string{"forge"}, []string{s1}
	})
	if d := e.derive("R-d-1"); d != DerivedNone {
		t.Fatalf("work steps still open, derived %q", d)
	}
	e.exec(`UPDATE steps SET state = 'done' WHERE req_id = 'R-d-1'`)
	if d := e.derive("R-d-1"); d != DerivedIntegrate {
		t.Fatalf("derived %q, want DT-2", d)
	}
	var typ, state, stage, deps, acc, touches string
	row := `SELECT type, state, stage, depends_on, acceptance, touches FROM steps WHERE id = 'R-d-1/S3'`
	e.read(row, nil, &typ, &state, &stage, &deps, &acc, &touches)
	if typ != "integrate" || state != "queued" || stage != "check" || deps != `["R-d-1/S1","R-d-1/S2"]` || acc != `["A1","A2"]` || touches != `["forge","pipeline"]` {
		t.Errorf("integrate step: %s %s/%s deps %s acceptance %s touches %s", typ, state, stage, deps, acc, touches)
	}
	if d := e.derive("R-d-1"); d != DerivedNone || e.count(`SELECT COUNT(*) FROM steps WHERE type = 'integrate'`) != 1 {
		t.Errorf("a second round derived %q or made a second integrate step", d)
	}
	e.exec(`UPDATE steps SET state = 'dropped', reason = 'replan' WHERE id = 'R-d-1/S3'`)
	if d := e.derive("R-d-1"); d != DerivedIntegrate || e.count(`SELECT COUNT(*) FROM steps WHERE type = 'integrate'`) != 2 {
		t.Errorf("after the integrate step was dropped derived %q, want DT-2 again", d)
	}
	e.exec(`UPDATE steps SET state = 'done' WHERE id = 'R-d-1/S4'`)
	if d := e.derive("R-d-1"); d != DerivedNone {
		t.Errorf("with the integrate step done derived %q", d)
	}
}

// DT-1: every work step is terminal but an outcome has no done step: the
// requirement gets replan_trigger (H01), the planner Run lists the reason; so
// does one whose work steps were all dropped. Nothing is derived while a hold is
// set, for a requirement the owner dropped (drop_all_steps) or one without work
// steps.
func TestDeriveReplansWhenOutcomeUncovered(t *testing.T) {
	e := newEnv(t)
	dropped := func(s *model.Step) { s.Reason = "dropped by plan" }
	e.req("R-d-2", twoOutcomes)
	e.step("R-d-2", model.StepBuild, model.StateDropped, model.StageCode, dropped)
	e.step("R-d-2", model.StepBuild, model.StateDone, model.StageReview)
	if d := e.derive("R-d-2"); d != DerivedReplan {
		t.Fatalf("derived %q, want DT-1", d)
	}
	if e.hold("R-d-2") != "replan" {
		t.Errorf("hold %s after DT-1, want replan", e.hold("R-d-2"))
	}
	rs := e.runs()
	var input string
	if len(rs) != 1 || rs[0].Role != "planner" {
		t.Fatalf("runs %+v, want one planner Run", rs)
	}
	e.read(`SELECT input FROM runs WHERE id = ?`, []any{rs[0].ID}, &input)
	if !strings.Contains(input, "outcome A2 is not covered") {
		t.Errorf("planner input %s lacks the uncovered outcome", input)
	}
	if d := e.derive("R-d-2"); d != DerivedNone {
		t.Errorf("under hold=replan derived %q", d)
	}
	if e.count(`SELECT COUNT(*) FROM steps WHERE type = 'integrate'`) != 0 {
		t.Error("an integrate step exists although an outcome is uncovered")
	}

	e.req("R-d-3")
	e.step("R-d-3", model.StepBuild, model.StateDropped, model.StageCode, dropped)
	if d := e.derive("R-d-3"); d != DerivedReplan {
		t.Errorf("every work step dropped: derived %q, want DT-1", d)
	}

	e.req("R-d-4", twoOutcomes)
	e.step("R-d-4", model.StepBuild, model.StateDone, model.StageReview)
	e.exec(`UPDATE requirements SET dropped_reason = 'owner dropped it' WHERE id = 'R-d-4'`)
	if d := e.derive("R-d-4"); d != DerivedNone || e.count(`SELECT COUNT(*) FROM requirements WHERE id = 'R-d-4' AND hold = 'none'`) != 1 {
		t.Errorf("a dropped requirement derived %q, want nothing", d)
	}
	e.req("R-d-5")
	e.step("R-d-5", model.StepIntegrate, model.StateDropped, model.StageCheck, dropped)
	if d := e.derive("R-d-5"); d != DerivedNone {
		t.Errorf("a requirement without work steps derived %q", d)
	}
}
