package blueprint

import (
	"slices"
	"strings"
	"testing"
)

// handedOff returns a run that failed both repair rounds and is handed off at
// head h9.
func handedOff(t *testing.T) *run {
	r := started(t)
	r.toChecking()
	r.do("check_fail", sig("a"))
	r.dispatch()
	r.toChecking()
	r.do("check_fail", sig("b"))
	r.dispatch(func(e *Event) { e.SessionID = "s2" })
	r.toChecking()
	r.do("check_fail", sig("c"), func(e *Event) { e.Head = "h9" })
	r.want(HandedOff)
	return r
}

func TestBlueprintHandoffContinueTransitions(t *testing.T) {
	r := handedOff(t)
	out := r.do("owner_continue", func(e *Event) { e.Head = "h10" })
	if out.RowID != "B97" || r.m.State != Checking {
		t.Fatalf("row %s state %s", out.RowID, r.m.State)
	}
	if r.m.RepairRounds != RepairCap || !r.m.PostHandoff || r.m.Hold != "" || r.m.OpenAsk {
		t.Fatalf("rounds %d post %v hold %q", r.m.RepairRounds, r.m.PostHandoff, r.m.Hold)
	}
	if !slices.Contains(out.Effects, "start_check") {
		t.Fatalf("effects %v", out.Effects)
	}
	if r.m.Counters["infra"] != 0 || len(r.m.SessionIDs) != 2 {
		t.Fatalf("other counters and sessions are kept: %v %v", r.m.Counters, r.m.SessionIDs)
	}
}

func TestBlueprintHandoffContinueNeedsMovedBranch(t *testing.T) {
	r := handedOff(t)
	r.reject("owner_continue", func(e *Event) { e.Head = "h9" })
	r.reject("owner_continue", func(e *Event) { e.Head = "" })
	r.want(HandedOff)
	// Only the three exits of a handed-off requirement exist.
	for _, name := range loadSpec(t).events() {
		if slices.Contains([]string{"owner_continue", "owner_drop", "deadline_passed"}, name) {
			continue
		}
		r.reject(name)
	}
	r.do("owner_continue", func(e *Event) { e.Head = "h10" })
}

func TestBlueprintHandoffContinueToMerged(t *testing.T) {
	r := handedOff(t)
	r.do("owner_continue", func(e *Event) { e.Head = "h10" })
	r.throughStages()
	r.want(Done)
	if r.m.Merged != 1 || len(r.m.SessionIDs) != 2 {
		t.Fatalf("merged %d sessions %v", r.m.Merged, r.m.SessionIDs)
	}
}

func TestBlueprintHandoffContinueFailureRehands(t *testing.T) {
	steps := []struct {
		fail string
		pre  []string
	}{
		{"check_fail", nil},
		{"review_changes", []string{"check_pass"}},
		{"ci_fail", []string{"check_pass", "review_approve"}},
		{"merge_conflict", []string{"check_pass", "review_approve", "ci_pass"}},
	}
	for _, s := range steps {
		r := handedOff(t)
		r.do("owner_continue", func(e *Event) { e.Head = "h10" })
		for _, p := range s.pre {
			r.do(p)
		}
		out := r.do(s.fail, sig("brand-new"), func(e *Event) { e.Head = "h11" })
		if r.m.State != HandedOff || r.m.RepairRounds != RepairCap || r.m.HandoffHead != "h11" {
			t.Errorf("%s: state %s rounds %d head %q (row %s)", s.fail, r.m.State, r.m.RepairRounds, r.m.HandoffHead, out.RowID)
		}
		if !slices.Contains(out.Effects, "notify_handoff") {
			t.Errorf("%s: effects %v", s.fail, out.Effects)
		}
		if len(r.m.SessionIDs) != 2 || r.m.NextSession == "repair" {
			t.Errorf("%s: a repair session was prepared after the handoff", s.fail)
		}
		// A second continue needs a newer head again.
		r.reject("owner_continue", func(e *Event) { e.Head = "h11" })
	}
}

func TestBlueprintNoStageAfterHandoff(t *testing.T) {
	d := loadSpec(t)
	for _, st := range []string{HandedOff, Done, Dropped, Rejected} {
		for _, c := range allCombos(d) {
			if c.State != st || c.Want == nil {
				continue
			}
			m, ev := scenario(c.State, c.Event, c.Guard)
			out, err := Decide(m, ev)
			if err != nil {
				t.Fatalf("%s/%s: %v", st, c.Event, err)
			}
			if out.To != st {
				// A leaving transition (continue, drop) is the only way out.
				if st != HandedOff || !slices.Contains([]string{"B97", "B99"}, out.RowID) {
					t.Errorf("%s left through %s", st, out.RowID)
				}
				continue
			}
			for _, e := range out.Effects {
				if strings.HasPrefix(e, "create_run:") || e == "start_check" {
					t.Errorf("%s/%s started work: %s", st, c.Event, e)
				}
			}
		}
	}
	r := handedOff(t)
	r.do("deadline_passed")
	if r.m.Counters["hold_reminders"] != 1 || r.last.RowID != "B95" {
		t.Fatalf("first reminder: %s %v", r.last.RowID, r.m.Counters)
	}
	if out := r.do("deadline_passed"); out.RowID != "B96" || len(out.Effects) != 0 || r.m.State != HandedOff {
		t.Fatalf("second wake: %s %v", out.RowID, out.Effects)
	}
}
