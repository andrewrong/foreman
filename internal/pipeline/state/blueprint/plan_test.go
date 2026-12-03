package blueprint

import (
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

// plan_fail goes back to the same author session with the failure as findings;
// it counts against plan_rounds, not repair_rounds.
func TestPlanFailResumesSameAuthor(t *testing.T) {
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
	if again.To != TestPlanning || again.Mode != "continue" || again.Session != "R-1-a1" {
		t.Errorf("redispatch: to %s mode %q session %q, want test_planning continue R-1-a1", again.To, again.Mode, again.Session)
	}
}

// The second failed attempt hands the requirement off with the findings written.
func TestPlanFailTwiceHandsOff(t *testing.T) {
	t.Parallel()
	m := mustDecide(t, planned(), dispatchEv("R-1-a1")).Machine
	for i := 0; i < Cap("plan_rounds"); i++ {
		m = mustDecide(t, m, Event{Name: "plan_fail"}).Machine
		m = mustDecide(t, m, dispatchEv("R-1-a1x")).Machine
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
// restart and the same author session continues.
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
	if again.To != TestPlanning || again.Session != "R-1-a1" || again.Mode != "continue" {
		t.Errorf("retry: to %s mode %q session %q, want test_planning continue R-1-a1", again.To, again.Mode, again.Session)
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
