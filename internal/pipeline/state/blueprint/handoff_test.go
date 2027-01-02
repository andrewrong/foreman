package blueprint

import (
	"errors"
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
	r.dispatch()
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
	if r.m.Counters["infra"] != 0 || len(r.m.SessionIDs) != 3 {
		t.Fatalf("other counters and sessions are kept: %v %v", r.m.Counters, r.m.SessionIDs)
	}
}

func TestBlueprintHandoffContinueNeedsMovedBranch(t *testing.T) {
	r := handedOff(t)
	// D-243: an unmoved head is not refused any more, it is the retry row (B101).
	if out := r.do("owner_continue", func(e *Event) { e.Head = "h9" }); out.RowID != "B101" {
		t.Fatalf("unmoved head took %s", out.RowID)
	}
	r = handedOff(t)
	if out := r.do("owner_continue", func(e *Event) { e.Head = "" }); out.RowID != "B101" {
		t.Fatalf("unknown head took %s", out.RowID)
	}
	r = handedOff(t)
	// Only the exits of a handed-off requirement exist (B121 has its own guard; B131 stays, D-720).
	for _, name := range loadSpec(t).events() {
		if slices.Contains([]string{"owner_continue", "owner_drop", "owner_revise", "deadline_passed", "owner_mark_revoked"}, name) {
			continue
		}
		r.reject(name)
	}
	if _, err := Decide(r.m, r.event("owner_revise")); !errors.Is(err, ErrInvalid) {
		t.Errorf("owner_revise on a hand-off that takes no parts: %v", err)
	}
	r.do("owner_continue", func(e *Event) { e.Head = "h10" })
}

func TestBlueprintHandoffContinueToMerged(t *testing.T) {
	r := handedOff(t)
	r.do("owner_continue", func(e *Event) { e.Head = "h10" })
	r.throughStages()
	r.want(Done)
	if r.m.Merged != 1 || len(r.m.SessionIDs) != 3 {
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
		if len(r.m.SessionIDs) != 3 || r.m.NextSession == "repair" {
			t.Errorf("%s: a repair session was prepared after the handoff", s.fail)
		}
		// A second continue on the same head is the retry row.
		if out := r.do("owner_continue", func(e *Event) { e.Head = "h11" }); out.RowID != "B101" {
			t.Errorf("%s: second continue took %s", s.fail, out.RowID)
		}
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
				if st != HandedOff || !slices.Contains([]string{"B08", "B97", "B99", "B101", "B102", "B106", "B111", "B112", "B121", "B135"}, out.RowID) {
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

// TestBlueprintContinueRetryMachine: the retry row resets the round counter and
// the failure signatures, clears post_handoff and prepares a repair session; a
// repeat of the old failure is repaired again instead of handing off at once.
func TestBlueprintContinueRetryMachine(t *testing.T) {
	r := handedOff(t)
	out := r.do("owner_continue", func(e *Event) { e.Head = "h9" })
	if out.RowID != "B101" || r.m.State != Queued || r.m.RepairRounds != 1 || r.m.PostHandoff || len(r.m.Signatures) != 0 || r.m.NextSession != "repair" {
		t.Fatalf("row %s: %+v", out.RowID, r.m)
	}
	d := r.dispatch()
	if d.Mode != "repair" || d.Session == r.m.SessionIDs[0] {
		t.Fatalf("mode %q session %q", d.Mode, d.Session)
	}
	r.toChecking()
	if o := r.do("check_fail", sig("c")); o.RowID != "B42" {
		t.Fatalf("the old failure after a retry took %s, want a new repair round", o.RowID)
	}
}
