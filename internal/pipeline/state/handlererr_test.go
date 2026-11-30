package state

import (
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// handlerConfigs are the configurations a handler runs in: every running
// stage of the work and integrate types, and waiting(ci).
func handlerConfigs() []struct {
	name  string
	typ   model.StepType
	state model.StepState
	stage model.Stage
	mut   func(*model.Step)
} {
	ci := func(s *model.Step) { s.Reason = "ci" }
	return []struct {
		name  string
		typ   model.StepType
		state model.StepState
		stage model.Stage
		mut   func(*model.Step)
	}{
		{"running(code)", model.StepBuild, model.StateRunning, model.StageCode, nil},
		{"running(check)", model.StepBuild, model.StateRunning, model.StageCheck, nil},
		{"running(review)", model.StepBuild, model.StateRunning, model.StageReview, nil},
		{"running(review) integrate", model.StepIntegrate, model.StateRunning, model.StageReview, nil},
		{"running(merge)", model.StepIntegrate, model.StateRunning, model.StageMerge, nil},
		{"waiting(ci)", model.StepIntegrate, model.StateWaiting, model.StageCheck, ci},
	}
}

func (e *env) startRun(id, stepID, role string) {
	e.t.Helper()
	e.exec(`INSERT INTO runs (id, req_id, step_id, role, status, spec_version, dir, config_rev, started_at)
		VALUES (?, 'R-t-1', ?, ?, 'running', 1, 'd', 1, '2026-11-28T09:57:00.000000000Z')`, id, stepID, role)
}

func (e *env) runStatus(id string) string {
	e.t.Helper()
	var s string
	e.read(`SELECT status FROM runs WHERE id = ?`, []any{id}, &s)
	return s
}

// test:tick-error-repeat-counts (D-151): the second identical handler error of
// a step puts it on the infra backoff; another error, or a Tick that went well,
// starts the count over. The count is in the database, not in memory.
func TestTickErrorRepeatCounts(t *testing.T) {
	for _, c := range handlerConfigs() {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.req("R-t-1")
			var mut []func(*model.Step)
			if c.mut != nil {
				mut = append(mut, c.mut)
			}
			st := e.step("R-t-1", c.typ, c.state, c.stage, mut...)
			orig := e.info(st)
			errEv := func(sig string) Event { return Event{Name: "tick_error", ErrSig: sig, Detail: sig} }

			e.transition(st, errEv("a"))
			wantInfo(t, e.info(st), orig.State, orig.Stage, orig.Reason)
			e.transition(st, errEv("b")) // another error: the count starts over
			wantInfo(t, e.info(st), orig.State, orig.Stage, orig.Reason)
			e.transition(st, Event{Name: "tick_ok"}) // a good Tick clears it
			if n := e.info(st).Counters["tick_errors"]; n != 0 {
				t.Fatalf("tick_errors = %d after a good Tick, want 0", n)
			}
			e.transition(st, errEv("a"))
			e.transition(st, errEv("a"))
			wantInfo(t, e.info(st), "waiting", orig.Stage, "infra")
			if n := e.info(st).Counters["infra"]; n != 1 {
				t.Fatalf("infra = %d, want 1", n)
			}
		})
	}
}

// The infra ladder is bounded: once infra is at its cap, the second identical
// error holds the requirement for the owner (H7) instead of waiting again.
func TestTickErrorAtInfraCapHolds(t *testing.T) {
	e := newEnv(t)
	e.req("R-t-1")
	st := e.step("R-t-1", model.StepBuild, model.StateRunning, model.StageCheck)
	e.exec(`UPDATE steps SET counters = '{"infra": 6}' WHERE id = ?`, st)
	for range 2 {
		e.transition(st, Event{Name: "tick_error", ErrSig: "x", Detail: "x"})
	}
	wantInfo(t, e.info(st), "waiting", "check", "hold")
	if e.hold("R-t-1") != "owner" {
		t.Fatalf("hold = %q, want owner", e.hold("R-t-1"))
	}
}

// test:needs-action-holds-at-once (D-151): an error only a person can fix holds
// the requirement on the first occurrence, with the Chinese reason in the ask.
func TestNeedsActionHoldsAtOnce(t *testing.T) {
	for _, c := range handlerConfigs() {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.req("R-t-1")
			var mut []func(*model.Step)
			if c.mut != nil {
				mut = append(mut, c.mut)
			}
			st := e.step("R-t-1", c.typ, c.state, c.stage, mut...)
			reason := "缺少 python 工具链，请 mise install"
			e.transition(st, Event{Name: "needs_action", Detail: reason, Ask: &AskContent{HItem: "H7", What: reason}})
			wantInfo(t, e.info(st), "waiting", string(c.stage), "hold")
			if e.hold("R-t-1") != "owner" {
				t.Fatalf("hold = %q, want owner", e.hold("R-t-1"))
			}
			var what, item string
			e.read(`SELECT what, h_item FROM asks WHERE req_id = 'R-t-1' AND status = 'open'`, nil, &what, &item)
			if what != reason || item != "H7" {
				t.Fatalf("ask = %q %q, want the Chinese reason under H7", item, what)
			}
			if n := e.info(st).Counters["infra"]; n != 0 {
				t.Fatalf("infra = %d, a needs-action hold must not use the backoff", n)
			}
		})
	}
}

// test:step-resume-leaves-infra-backoff (D-151): foreman resume sends step_resume,
// which dispatches a step that waits on the infra backoff at once.
func TestStepResumeLeavesInfraBackoff(t *testing.T) {
	e := newEnv(t)
	e.req("R-t-1")
	st := e.step("R-t-1", model.StepBuild, model.StateRunning, model.StageCheck)
	e.transition(st, Event{Name: "infra", Detail: "net down"})
	wantInfo(t, e.info(st), "waiting", "check", "infra")
	wantRow(t, e.transition(st, Event{Name: "step_resume"}).RowID, "S99")
	wantInfo(t, e.info(st), "queued", "check", "")
}

// test:step-and-run-end-together (D-151): the Run an event ends changes in the
// same transaction as the step, only when the step leaves its state.
func TestStepAndRunEndTogether(t *testing.T) {
	e := newEnv(t)
	e.req("R-t-1")
	st := e.step("R-t-1", model.StepBuild, model.StateRunning, model.StageCheck)
	e.startRun("r1", st, "check")
	end := &RunEnd{RunID: "r1", Outcome: "infra"}
	e.transition(st, Event{Name: "tick_error", ErrSig: "z", Detail: "z", RunEnd: end}) // stays
	if got := e.runStatus("r1"); got != "running" {
		t.Fatalf("Run is %s after a first error, want running", got)
	}
	e.transition(st, Event{Name: "tick_error", ErrSig: "z", Detail: "z", RunEnd: end}) // leaves
	if got := e.runStatus("r1"); got != "ended" {
		t.Fatalf("Run is %s after the step left running, want ended", got)
	}
	var outcome string
	e.read(`SELECT outcome FROM runs WHERE id = 'r1'`, nil, &outcome)
	if outcome != "infra" {
		t.Fatalf("outcome = %q", outcome)
	}
}
