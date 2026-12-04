package blueprint

import (
	"fmt"
	"slices"
	"testing"
)

// planned is a queued requirement whose test plan is still to be written.
func planned() Machine {
	m := New()
	m.State, m.Branch, m.Plan, m.NextSession = Queued, "br", "pending", "plan"
	return m
}

func dispatchEv(session string) Event {
	return Event{Name: "dispatch", DepsDone: true, LeaseOK: true, SessionID: session}
}

func mustDecide(t *testing.T, m Machine, ev Event) Outcome {
	t.Helper()
	out, err := Decide(m, ev)
	if err != nil {
		t.Fatalf("%s in %s: %v", ev.Name, m.State, err)
	}
	if err := CheckInvariants(m, out); err != nil {
		t.Fatalf("%s in %s: %v", ev.Name, m.State, err)
	}
	return out
}

// A requirement whose plan is pending is dispatched to the author, not the
// coder: the author gets its own session, the coder session list stays empty.
func TestPlanDispatchStartsAuthor(t *testing.T) {
	t.Parallel()
	out := mustDecide(t, planned(), dispatchEv("R-1-a1"))
	if out.To != TestPlanning || out.Mode != "initial" || out.Session != "R-1-a1" {
		t.Fatalf("to %s mode %q session %q, want test_planning initial R-1-a1", out.To, out.Mode, out.Session)
	}
	if !slices.Contains(out.Effects, "create_run:author") {
		t.Errorf("effects %v lack create_run:author", out.Effects)
	}
	if out.Machine.AuthorSession != "R-1-a1" || len(out.Machine.SessionIDs) != 0 || out.Machine.NextSession != "" {
		t.Errorf("machine: author %q coder sessions %v next %q", out.Machine.AuthorSession, out.Machine.SessionIDs, out.Machine.NextSession)
	}
}

// A valid draft enters the plan stage: the requirement is queued with its plan
// pending, so the first dispatch runs the author and not the coder (D-247).
func TestDraftValidStartsPlanStage(t *testing.T) {
	t.Parallel()
	out := mustDecide(t, New(), Event{Name: "draft_valid", Branch: "foreman/R-1"})
	if out.To != Queued || out.Machine.Plan != "pending" || out.Machine.NextSession != "plan" {
		t.Fatalf("to %s plan %q next %q, want queued pending plan", out.To, out.Machine.Plan, out.Machine.NextSession)
	}
	d := mustDecide(t, out.Machine, dispatchEv("R-1-a1"))
	if d.To != TestPlanning || !slices.Contains(d.Effects, "create_run:author") {
		t.Errorf("first dispatch: to %s effects %v, want test_planning with create_run:author", d.To, d.Effects)
	}
}

// A requirement without a plan flag (one that started before the stage existed)
// still goes straight to the coder.
func TestPlanAbsentDispatchesCoder(t *testing.T) {
	t.Parallel()
	m := planned()
	m.Plan, m.NextSession = "", ""
	out := mustDecide(t, m, dispatchEv("R-1-s1"))
	if out.To != Coding || out.Mode != "initial" {
		t.Fatalf("to %s mode %q, want coding initial", out.To, out.Mode)
	}
}

// plan_ok marks the plan done and queues the coder's first session.
func TestPlanOkQueuesCoder(t *testing.T) {
	t.Parallel()
	m := mustDecide(t, planned(), dispatchEv("R-1-a1")).Machine
	out := mustDecide(t, m, Event{Name: "plan_ok"})
	if out.To != Queued || out.Machine.Plan != "done" || out.Machine.NextSession != "initial" {
		t.Fatalf("to %s plan %q next %q, want queued done initial", out.To, out.Machine.Plan, out.Machine.NextSession)
	}
	c := mustDecide(t, out.Machine, dispatchEv("R-1-s1"))
	if c.To != Coding || c.Mode != "initial" || c.Session != "R-1-s1" {
		t.Errorf("after plan_ok: to %s mode %q session %q, want coding initial R-1-s1", c.To, c.Mode, c.Session)
	}
	if c.Machine.AuthorSession != "R-1-a1" {
		t.Errorf("author session %q lost", c.Machine.AuthorSession)
	}
}

// test:plan-fail-starts-fresh-author (D-278): plan_fail goes back to a NEW author
// session with the failure as findings (the transcript is not resumed); it counts
// against plan_rounds, not repair_rounds.
func TestPlanFailStartsFreshAuthor(t *testing.T) {
	t.Parallel()
	m := mustDecide(t, planned(), dispatchEv("R-1-a1")).Machine
	out := mustDecide(t, m, Event{Name: "plan_fail", Signature: "red_check"})
	if out.To != Queued || out.RowID == "" {
		t.Fatalf("to %s, want queued", out.To)
	}
	if !slices.Contains(out.Effects, "add_findings:plan") {
		t.Errorf("effects %v lack add_findings:plan", out.Effects)
	}
	if out.Machine.Counters["plan_rounds"] != 1 || out.Machine.RepairRounds != 0 || out.Machine.NextSession != "plan" {
		t.Errorf("plan_rounds %d repair_rounds %d next %q", out.Machine.Counters["plan_rounds"], out.Machine.RepairRounds, out.Machine.NextSession)
	}
	again := mustDecide(t, out.Machine, dispatchEv("R-1-a2"))
	if again.To != TestPlanning || again.Mode != "initial" || again.Session != "R-1-a2" || again.Machine.AuthorSession != "R-1-a2" {
		t.Errorf("redispatch: to %s mode %q session %q, want test_planning initial R-1-a2", again.To, again.Mode, again.Session)
	}
}

// The second failed attempt hands the requirement off with the findings written.
func TestPlanFailTwiceHandsOff(t *testing.T) {
	t.Parallel()
	m := mustDecide(t, planned(), dispatchEv("R-1-a1")).Machine
	for i := 0; i < Cap("plan_rounds"); i++ {
		m = mustDecide(t, m, Event{Name: "plan_fail"}).Machine
		m = mustDecide(t, m, dispatchEv(fmt.Sprintf("R-1-a%d", i+2))).Machine
	}
	out := mustDecide(t, m, Event{Name: "plan_fail", Detail: "the tests pass already"})
	if out.To != HandedOff {
		t.Fatalf("to %s, want handed_off", out.To)
	}
	for _, want := range []string{"add_findings:plan", "notify_handoff"} {
		if !slices.Contains(out.Effects, want) {
			t.Errorf("effects %v lack %s", out.Effects, want)
		}
	}
}

// The owner's retry of a handed-off plan re-enters plan_tests: the counters
// restart and a new author session starts (D-278).
func TestPlanRetryReentersAuthor(t *testing.T) {
	t.Parallel()
	m := planned()
	m.State, m.AuthorSession = HandedOff, "R-1-a1"
	m.Counters["plan_rounds"] = Cap("plan_rounds")
	m.HandoffHead = "h1"
	out := mustDecide(t, m, Event{Name: "owner_continue", Head: "h1"})
	if out.To != Queued || out.Machine.Counters["plan_rounds"] != 0 || out.Machine.NextSession != "plan" {
		t.Fatalf("to %s plan_rounds %d next %q, want queued 0 plan", out.To, out.Machine.Counters["plan_rounds"], out.Machine.NextSession)
	}
	again := mustDecide(t, out.Machine, dispatchEv("R-1-a9"))
	if again.To != TestPlanning || again.Session != "R-1-a9" || again.Mode != "initial" {
		t.Errorf("retry: to %s mode %q session %q, want test_planning initial R-1-a9", again.To, again.Mode, again.Session)
	}
}

// An infra failure of the author backs off and comes back to plan_tests, not to
// the coder.
func TestPlanInfraWaitsThenReplans(t *testing.T) {
	t.Parallel()
	m := mustDecide(t, planned(), dispatchEv("R-1-a1")).Machine
	out := mustDecide(t, m, Event{Name: "infra"})
	if out.To != Waiting || out.Machine.NextSession != "plan" || out.Machine.ResumeStage != Queued {
		t.Fatalf("to %s next %q resume %q, want waiting plan queued", out.To, out.Machine.NextSession, out.Machine.ResumeStage)
	}
}

// test:plan-infra-retry-starts-fresh-author (D-278): after an infra wait the
// author starts a new session; the failure stays in the plan findings.
func TestPlanInfraRetryStartsFreshAuthor(t *testing.T) {
	t.Parallel()
	m := mustDecide(t, planned(), dispatchEv("R-1-a1")).Machine
	w := mustDecide(t, m, Event{Name: "infra"}).Machine
	w.State = Queued // the wait ended (B10..B12 return to the resume stage)
	out := mustDecide(t, w, dispatchEv("R-1-a2"))
	if out.To != TestPlanning || out.Mode != "initial" || out.Session != "R-1-a2" {
		t.Fatalf("to %s mode %q session %q, want test_planning initial R-1-a2", out.To, out.Mode, out.Session)
	}
}

// test:plan-max-turns-resumes-author (D-278): an author cut off by its turn cap
// has nothing to correct; its session is resumed, within plan_rounds.
func TestPlanMaxTurnsResumesAuthor(t *testing.T) {
	t.Parallel()
	m := mustDecide(t, planned(), dispatchEv("R-1-a1")).Machine
	out := mustDecide(t, m, Event{Name: "plan_max_turns"})
	if out.To != Queued || out.Machine.NextSession != "continue" || out.Machine.Counters["plan_rounds"] != 1 {
		t.Fatalf("to %s next %q plan_rounds %d, want queued continue 1", out.To, out.Machine.NextSession, out.Machine.Counters["plan_rounds"])
	}
	again := mustDecide(t, out.Machine, dispatchEv("R-1-a2"))
	if again.To != TestPlanning || again.Mode != "continue" || again.Session != "R-1-a1" || again.Machine.AuthorSession != "R-1-a1" {
		t.Errorf("redispatch: to %s mode %q session %q, want test_planning continue R-1-a1", again.To, again.Mode, again.Session)
	}
	// a cut-off that keeps coming back hands off at the cap
	m = out.Machine
	for range Cap("plan_rounds") - 1 {
		m = mustDecide(t, mustDecide(t, m, dispatchEv("R-1-a3")).Machine, Event{Name: "plan_max_turns"}).Machine
	}
	if end := mustDecide(t, mustDecide(t, m, dispatchEv("R-1-a3")).Machine, Event{Name: "plan_max_turns"}); end.To != HandedOff {
		t.Errorf("at the cap: to %s, want handed_off", end.To)
	}
}

// test:plan-fresh-retry-needs-new-session (D-278): a fresh author retry needs a
// session id it has not used.
func TestPlanFreshRetryNeedsNewSession(t *testing.T) {
	t.Parallel()
	m := mustDecide(t, planned(), dispatchEv("R-1-a1")).Machine
	q := mustDecide(t, m, Event{Name: "plan_fail"}).Machine
	for _, id := range []string{"", "R-1-a1"} {
		if _, err := Decide(q, dispatchEv(id)); err == nil {
			t.Errorf("session id %q accepted for a fresh retry", id)
		}
	}
}

// test:plan-max-turns-then-fail-starts-fresh-author (D-278): the continue
// marker of a max_turns author does not leak: entering test_planning clears it,
// so a plan_fail after the resumed run starts a new session.
func TestPlanMaxTurnsThenFailStartsFreshAuthor(t *testing.T) {
	t.Parallel()
	m := mustDecide(t, planned(), dispatchEv("R-1-a1")).Machine
	m = mustDecide(t, m, Event{Name: "plan_max_turns"}).Machine
	m = mustDecide(t, m, dispatchEv("R-1-a2")).Machine
	if m.NextSession != "" {
		t.Fatalf("next_session %q after the continue dispatch, want cleared", m.NextSession)
	}
	m = mustDecide(t, m, Event{Name: "plan_fail"}).Machine
	if out := mustDecide(t, m, dispatchEv("R-1-a3")); out.Mode != "initial" || out.Session != "R-1-a3" {
		t.Errorf("after a fail: mode %q session %q, want initial R-1-a3", out.Mode, out.Session)
	}
}
