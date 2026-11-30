package state

import (
	"encoding/json"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// D-138 2 tests: the foreman-defect hold.

type askRow struct {
	ID, Category, Recommended, Status string
	Options                           []string
}

// asks lists the asks of a requirement, oldest first.
func (e *env) asks(req string) []askRow {
	e.t.Helper()
	var out []askRow
	n := e.count(`SELECT COUNT(*) FROM asks WHERE req_id = ?`, req)
	for i := 0; i < n; i++ {
		var a askRow
		var opts string
		e.read(`SELECT id, COALESCE(category, ''), recommended, status, options FROM asks WHERE req_id = ? ORDER BY sent_at, id LIMIT 1 OFFSET ?`,
			[]any{req, i}, &a.ID, &a.Category, &a.Recommended, &a.Status, &opts)
		var os []model.AskOption
		if err := json.Unmarshal([]byte(opts), &os); err != nil {
			e.t.Fatal(err)
		}
		for _, o := range os {
			a.Options = append(a.Options, o.ID)
		}
		out = append(out, a)
	}
	return out
}

func (e *env) foremanHold(req string) model.ForemanHold {
	e.t.Helper()
	var raw string
	e.read(`SELECT COALESCE(foreman_defect, '{}') FROM requirements WHERE id = ?`, []any{req}, &raw)
	var h model.ForemanHold
	if err := json.Unmarshal([]byte(raw), &h); err != nil {
		e.t.Fatal(err)
	}
	return h
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// heldBySession: a session declares a foreman defect on a running step.
func heldBySession(t *testing.T, defect *model.ForemanDefect) {
	e := newEnv(t)
	e.req("R-t-30")
	st := e.step("R-t-30", model.StepBuild, model.StateRunning, model.StageCode)
	other := e.step("R-t-30", model.StepBuild, model.StateQueued, model.StageCode)
	before := len(e.runs())
	out := e.transition(st, Event{Name: "foreman_defect", Defect: defect})
	wantRow(t, out.RowID, "S83")
	wantInfo(t, e.info(st), "waiting", "code", "hold")
	if got := e.info(st).Resume; got != "code" {
		t.Errorf("resume_stage = %q, want code", got)
	}
	if h := e.hold("R-t-30"); h != HoldForeman {
		t.Fatalf("hold = %q, want foreman", h)
	}
	for name, n := range e.info(st).Counters {
		if n != 0 {
			t.Errorf("step counter %s = %d, a defect must not spend a retry", name, n)
		}
	}
	for _, name := range []string{"replans", "planner_failures", "req_rescues", "fix_steps", "access_requests"} {
		if n := e.reqCounter("R-t-30", name); n != 0 {
			t.Errorf("req counter %s = %d, want 0", name, n)
		}
	}
	as := e.asks("R-t-30")
	if len(as) != 1 || as[0].Status != "open" || as[0].Category != "F" || as[0].Recommended != "wait" ||
		!sameStrings(as[0].Options, []string{"wait", "drop", "workaround"}) {
		t.Fatalf("asks = %+v, want one open category F ask with wait (recommended), drop, workaround", as)
	}
	// the queued step was held with the requirement; a dispatch changes nothing and nothing starts
	wantInfo(t, e.info(other), "waiting", "code", "hold")
	wantRow(t, e.transition(other, dispatchOK()).RowID, "")
	if n := len(e.runs()); n != before {
		t.Errorf("runs went from %d to %d while held", before, n)
	}
	if h := e.foremanHold("R-t-30"); h.Reason != defect.Reason || h.Count != 1 || h.Resumed || h.Again || h.Signature == "" {
		t.Errorf("recorded defect = %+v", h)
	}
}

func TestForemanDefectHoldsRequirement(t *testing.T) {
	defect := &model.ForemanDefect{Reason: "CI reads a PR body line foreman does not write", Evidence: "log: missing Contracts line",
		Workaround: "write the line into the commit message"}

	t.Run("a session declares it: hold, one ask, nothing dispatched, no retry spent", func(t *testing.T) { heldBySession(t, defect) })

	t.Run("no workaround, no workaround option", func(t *testing.T) {
		e := newEnv(t)
		e.req("R-t-31")
		st := e.step("R-t-31", model.StepBuild, model.StateRunning, model.StageReview)
		e.transition(st, Event{Name: "foreman_defect", Defect: &model.ForemanDefect{Reason: "r", Evidence: "e"}})
		as := e.asks("R-t-31")
		if len(as) != 1 || !sameStrings(as[0].Options, []string{"wait", "drop"}) {
			t.Fatalf("asks = %+v, want options wait, drop", as)
		}
	})

	t.Run("a rescuer decides it at requirement scope", func(t *testing.T) {
		e := newEnv(t)
		e.req("R-t-32", func(r *model.Requirement) { r.Hold = model.HoldRescue })
		st := e.step("R-t-32", model.StepBuild, model.StateWaiting, model.StageCode, func(s *model.Step) { s.Reason = "hold"; s.ResumeStage = model.StageCode })
		out := e.transitionReq("R-t-32", Event{Name: "rescue_decision", Decision: "foreman_defect", Defect: defect})
		wantRow(t, out.RowID, "H27")
		if h := e.hold("R-t-32"); h != HoldForeman {
			t.Fatalf("hold = %q, want foreman", h)
		}
		wantInfo(t, e.info(st), "waiting", "code", "hold")
		if as := e.asks("R-t-32"); len(as) != 1 || as[0].Category != "F" {
			t.Errorf("asks = %+v", as)
		}
	})

	t.Run("a rescuer decides it at step scope", func(t *testing.T) {
		e := newEnv(t)
		e.req("R-t-33")
		st := e.step("R-t-33", model.StepBuild, model.StateWaiting, model.StageCode, func(s *model.Step) { s.Reason = "rescue" })
		wantRow(t, e.transition(st, Event{Name: "rescue_decision", Decision: "foreman_defect", Defect: defect}).RowID, "S27")
		wantInfo(t, e.info(st), "waiting", "code", "hold")
		if h := e.hold("R-t-33"); h != HoldForeman {
			t.Fatalf("hold = %q, want foreman", h)
		}
	})
}

// D-138 2: after a new version resumed the hold, the same failure signature
// comes back: the requirement returns to hold=foreman (not to rescue) and the
// new ask is marked as a repeat.
func TestForemanDefectRecursAfterResume(t *testing.T) {
	e := newEnv(t)
	e.req("R-t-34")
	st := e.step("R-t-34", model.StepBuild, model.StateRunning, model.StageCheck)
	fail := Event{Name: "check_fail", FailingTests: []string{"pr.body"}, LogTail: "pr body lacks Contracts line (run 17)"}
	wantRow(t, e.transition(st, fail).RowID, "S50")
	e.exec(`UPDATE steps SET state = 'running', stage = 'check' WHERE id = ?`, st)
	wantRow(t, e.transition(st, Event{Name: "foreman_defect", Defect: &model.ForemanDefect{Reason: "CI reads a PR body line foreman does not write", Evidence: "log: missing Contracts line"}}).RowID, "S83")
	e.transitionReq("R-t-34", Event{Name: "foreman_resume"})
	if h := e.hold("R-t-34"); h != HoldNone {
		t.Fatalf("hold after the resume = %q, want none", h)
	}
	e.exec(`UPDATE steps SET state = 'running', stage = 'check' WHERE id = ?`, st)
	again := Event{Name: "check_fail", FailingTests: []string{"pr.body"}, LogTail: "pr body lacks Contracts line (run 23)"}
	wantRow(t, e.transition(st, again).RowID, "S50c")
	wantInfo(t, e.info(st), "waiting", "check", "hold")
	if h := e.hold("R-t-34"); h != HoldForeman {
		t.Fatalf("hold = %q, want foreman again", h)
	}
	if h := e.foremanHold("R-t-34"); h.Count != 2 || !h.Again || h.Resumed {
		t.Errorf("recorded defect = %+v, want the second hold marked as a repeat", h)
	}
	if as := e.asks("R-t-34"); len(as) != 2 || as[0].Status != "moot" || as[1].Status != "open" {
		t.Errorf("asks = %+v, want the first moot and a new open one", as)
	}
}

// A hold nobody answers stays: no deadline moves it to parked, nothing else
// triggers it, and its steps cost nothing.
func TestForemanHoldStaysWithoutAnAnswer(t *testing.T) {
	e := newEnv(t)
	e.req("R-t-35")
	st := e.step("R-t-35", model.StepBuild, model.StateRunning, model.StageCode)
	e.transition(st, Event{Name: "foreman_defect", Defect: &model.ForemanDefect{Reason: "r", Evidence: "e"}})
	var dl *string
	e.read(`SELECT hold_deadline FROM requirements WHERE id = ?`, []any{"R-t-35"}, &dl)
	if dl != nil {
		t.Errorf("hold_deadline = %q, a foreman hold has none", *dl)
	}
	for _, ev := range []string{"deadline_passed", "replan_trigger", "rescue_trigger", "owner_trigger", "foreman_trigger"} {
		e.transitionReq("R-t-35", Event{Name: ev})
		if h := e.hold("R-t-35"); h != HoldForeman {
			t.Fatalf("hold = %q after %s, want foreman", h, ev)
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM asks WHERE req_id = 'R-t-35'`); n != 1 {
		t.Errorf("%d asks, want the one", n)
	}
	// triggers that arrived meanwhile are not replayed after the resume
	e.transitionReq("R-t-35", Event{Name: "foreman_resume"})
	if h := e.hold("R-t-35"); h != HoldNone {
		t.Errorf("hold after the resume = %q, want none", h)
	}
}

// The owner's answers: wait keeps the hold and settles the ask, drop ends the
// requirement, workaround resumes with the session's way round.
func TestForemanHoldOwnerAnswers(t *testing.T) {
	held := func(t *testing.T, id string, workaround string) (*env, string) {
		e := newEnv(t)
		e.req(id)
		st := e.step(id, model.StepBuild, model.StateRunning, model.StageCode)
		e.transition(st, Event{Name: "foreman_defect", Defect: &model.ForemanDefect{Reason: "r", Evidence: "e", Workaround: workaround}})
		return e, st
	}
	t.Run("wait", func(t *testing.T) {
		e, st := held(t, "R-t-36", "w")
		wantRow(t, e.transitionReq("R-t-36", Event{Name: "owner_answer", Answer: "wait", AnswerOption: "wait"}).RowID, "H28")
		if h := e.hold("R-t-36"); h != HoldForeman {
			t.Fatalf("hold = %q, want foreman", h)
		}
		if as := e.asks("R-t-36"); len(as) != 1 || as[0].Status != "answered" {
			t.Errorf("asks = %+v, want the one answered", as)
		}
		wantInfo(t, e.info(st), "waiting", "code", "hold")
	})
	t.Run("workaround", func(t *testing.T) {
		e, st := held(t, "R-t-38", "write the line into the commit message")
		wantRow(t, e.transitionReq("R-t-38", Event{Name: "owner_answer", Answer: "workaround", AnswerOption: "workaround"}).RowID, "H30")
		wantInfo(t, e.info(st), "queued", "code", "")
		var g string
		e.read(`SELECT COALESCE(guidance, '') FROM steps WHERE id = ?`, []any{st}, &g)
		if g == "" {
			t.Error("the released step carries no guidance")
		}
		if h := e.foremanHold("R-t-38"); h.Resumed {
			t.Error("a workaround is not a foreman fix: resumed must stay false")
		}
	})
	t.Run("an unknown option is refused", func(t *testing.T) {
		e, _ := held(t, "R-t-39", "")
		if _, err := e.eng.TransitionReq(e.ctx, e.db, "R-t-39", Event{Name: "owner_answer", Answer: "workaround", AnswerOption: "workaround"}); err == nil {
			t.Error("workaround was accepted although the ask did not offer it")
		}
	})
}

// The owner may end the requirement: with the drop option or the terminate button.
func TestForemanHoldOwnerDrop(t *testing.T) {
	e := newEnv(t)
	e.req("R-t-37")
	st := e.step("R-t-37", model.StepBuild, model.StateRunning, model.StageCode)
	e.transition(st, Event{Name: "foreman_defect", Defect: &model.ForemanDefect{Reason: "r", Evidence: "e"}})
	wantRow(t, e.transitionReq("R-t-37", Event{Name: "owner_answer", Answer: "drop", AnswerOption: "drop", DropReason: "dropped by the owner"}).RowID, "H29")
	if h := e.hold("R-t-37"); h != HoldNone {
		t.Fatalf("hold = %q, want none", h)
	}
	if s := e.info(st).State; s != "dropped" {
		t.Errorf("step state = %q, want dropped", s)
	}
	if as := e.asks("R-t-37"); len(as) != 1 || as[0].Status != "answered" {
		t.Errorf("asks = %+v, want the one answered", as)
	}
	t.Run("terminate button", func(t *testing.T) {
		button(t)
	})
}

func button(t *testing.T) {
	e := newEnv(t)
	e.req("R-t-40")
	st := e.step("R-t-40", model.StepBuild, model.StateRunning, model.StageCode)
	e.transition(st, Event{Name: "foreman_defect", Defect: &model.ForemanDefect{Reason: "r", Evidence: "e"}})
	wantRow(t, e.transitionReq("R-t-40", Event{Name: "owner_drop", DropReason: "dropped by the owner"}).RowID, "H24")
	if s := e.info(st).State; s != "dropped" {
		t.Errorf("step state = %q, want dropped", s)
	}
}
