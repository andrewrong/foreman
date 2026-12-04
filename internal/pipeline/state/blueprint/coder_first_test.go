package blueprint

import (
	"slices"
	"testing"
)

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

// A valid draft is queued for the coder: the first dispatch runs a coder
// session and no other role (D-282: the coder writes its own tests).
func TestDraftValidQueuesCoderFirst(t *testing.T) {
	t.Parallel()
	out := mustDecide(t, New(), Event{Name: "draft_valid", Branch: "foreman/R-1"})
	if out.To != Queued || out.Machine.NextSession != "initial" || out.Machine.Plan != "" {
		t.Fatalf("to %s next %q plan %q, want queued initial and no plan", out.To, out.Machine.NextSession, out.Machine.Plan)
	}
	d := mustDecide(t, out.Machine, dispatchEv("R-1-s1"))
	if d.To != Coding || d.Mode != "initial" || d.Session != "R-1-s1" || !slices.Contains(d.Effects, "create_run:coder(mode=next_session)") {
		t.Errorf("first dispatch: to %s mode %q session %q effects %v, want a coder run", d.To, d.Mode, d.Session, d.Effects)
	}
	if slices.Contains(d.Effects, "create_run:author") {
		t.Errorf("effects %v start an author", d.Effects)
	}
}

// A requirement handed off while the retired test_planning stage was pending
// (legacy plan=pending) resumes into a coder run on the owner's continue.
func TestLegacyPlanPendingContinuesIntoCoder(t *testing.T) {
	t.Parallel()
	m := New()
	m.State, m.Branch, m.Plan = HandedOff, "br", "pending"
	out := mustDecide(t, m, Event{Name: "owner_continue", Head: "h1"})
	if out.To != Queued || out.Machine.NextSession != "initial" || out.Machine.Plan != "done" {
		t.Fatalf("to %s next %q plan %q, want queued initial done", out.To, out.Machine.NextSession, out.Machine.Plan)
	}
	d := mustDecide(t, out.Machine, dispatchEv("R-1-s1"))
	if d.To != Coding || d.Mode != "initial" {
		t.Errorf("dispatch: to %s mode %q, want coding initial", d.To, d.Mode)
	}
}

func TestStagesHaveNoAuthor(t *testing.T) {
	t.Parallel()
	for _, s := range Stages() {
		if s.Role == "author" || s.Name == "test_planning" {
			t.Errorf("stage %s role %s still in the pipeline", s.Name, s.Role)
		}
	}
	if slices.Contains(Counters(), "plan_rounds") || slices.Contains(Counters(), "objections") {
		t.Errorf("author counters survive: %v", Counters())
	}
}
