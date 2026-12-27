package blueprint

import (
	"errors"
	"slices"
	"testing"
)

// bundleInReview drives a bundle of n parts to the first part's review.
func bundleInReview(t *testing.T, n int) *run {
	t.Helper()
	r := &run{t: t, m: New()}
	r.do("draft_valid", func(e *Event) { e.Branch = "br"; e.Parts = n })
	r.dispatch()
	r.toChecking()
	r.do("check_pass")
	r.want(Reviewing)
	return r
}

func TestBundleDraftValidRecordsTheParts(t *testing.T) {
	r := bundleInReview(t, 3)
	if r.m.PartsTotal != 3 || r.m.PartIdx != 0 {
		t.Fatalf("parts %d idx %d, want 3 and 0", r.m.PartsTotal, r.m.PartIdx)
	}
	plain := inReview(t)
	if plain.m.PartsTotal != 0 {
		t.Fatalf("an ordinary requirement has %d parts", plain.m.PartsTotal)
	}
}

func TestBundleApprovedPartStartsTheNextOnTheSameBranch(t *testing.T) {
	r := bundleInReview(t, 3)
	r.m.RepairRounds, r.m.Signatures, r.m.PostHandoff = 2, []string{"x"}, true
	r.m.Counters["infra"] = 1
	r.m.CostByRole["coder"] = 4
	out := r.do("review_approve", func(e *Event) { e.Head = "p1end" })
	if out.RowID != "B117" || r.m.State != Queued || r.m.PartIdx != 1 || r.m.NextSession != "part" {
		t.Fatalf("row %s state %s idx %d next %q", out.RowID, r.m.State, r.m.PartIdx, r.m.NextSession)
	}
	if r.m.ReviewedSHA != "p1end" || r.m.Branch != "br" {
		t.Fatalf("part start %q branch %q", r.m.ReviewedSHA, r.m.Branch)
	}
	for _, e := range []string{"advance_part", "swap_part_spec"} {
		if !slices.Contains(out.Effects, e) {
			t.Fatalf("effects %v lack %s", out.Effects, e)
		}
	}
	if r.m.RepairRounds != 0 || r.m.Signatures != nil || r.m.PostHandoff || r.m.Pending != nil || len(r.m.Counters) != 0 {
		t.Fatalf("the new part inherited the old budget: %+v", r.m)
	}
}

func TestBundleLastPartGoesToCi(t *testing.T) {
	r := bundleInReview(t, 2)
	r.do("review_approve")
	r.dispatch()
	r.toChecking()
	r.do("check_pass")
	out := r.do("review_approve")
	if out.RowID != "B50" || r.m.State != CIWait || r.m.PartIdx != 1 {
		t.Fatalf("row %s state %s idx %d", out.RowID, r.m.State, r.m.PartIdx)
	}
	if slices.Contains(out.Effects, "advance_part") {
		t.Fatalf("last part advanced: %v", out.Effects)
	}
}

func TestBundleOrdinaryRequirementKeepsItsReviewRow(t *testing.T) {
	r := inReview(t)
	out := r.do("review_approve")
	if out.RowID != "B50" || r.m.State != CIWait {
		t.Fatalf("row %s state %s", out.RowID, r.m.State)
	}
}

func TestBundleNextPartRunsAFreshSession(t *testing.T) {
	r := bundleInReview(t, 2)
	r.do("review_approve")
	first := r.m.SessionIDs[0]
	if _, err := Decide(r.m, r.event("dispatch", func(e *Event) { e.SessionID = first })); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a part reusing session %s: %v", first, err)
	}
	out := r.dispatch(func(e *Event) { e.SessionID = "part-2" })
	if out.Mode != "part" || out.Session != "part-2" || len(r.m.SessionIDs) != 2 || r.m.Active != "part-2" {
		t.Fatalf("mode %q session %q ids %v", out.Mode, out.Session, r.m.SessionIDs)
	}
	if r.m.FreshRepair {
		t.Fatal("a part session is not a repair session")
	}
}

func TestBundleEachPartHasItsOwnCostAndTurnBudget(t *testing.T) {
	r := bundleInReview(t, 2)
	r.m.CostRaises = 0
	r.m.CostByRole["coder"] = 4.5
	r.m.Turns = 90
	r.do("review_approve")
	if r.m.CostCap != r.m.CostTotal()+BudgetOf(0).CostUSD || r.m.TurnCeiling < r.m.Turns+BudgetOf(0).Turns {
		t.Fatalf("cap %.2f total %.2f ceiling %d turns %d", r.m.CostCap, r.m.CostTotal(), r.m.TurnCeiling, r.m.Turns)
	}
	r.dispatch(func(e *Event) { e.SessionID = "part-2" })
	if r.m.State != Coding {
		t.Fatalf("part 2 not started: %s", r.m.State)
	}
	// the first breach in part 2 is raised by itself again, not held
	r.m.CostByRole["coder"] += BudgetOf(0).CostUSD + 0.5
	r.do("coder_ok")
	out := r.do("check_pass")
	if out.To != Reviewing || !slices.Contains(out.Effects, "auto_raise_cost") {
		t.Fatalf("to %s effects %v: the second part did not get its own first raise", out.To, out.Effects)
	}
}

func TestBundleReviewChangesInAPartRepairsThatPart(t *testing.T) {
	r := bundleInReview(t, 2)
	r.do("review_approve")
	r.dispatch(func(e *Event) { e.SessionID = "part-2" })
	r.toChecking()
	r.do("check_pass")
	out := r.do("review_changes", func(e *Event) { e.Signature = "s" })
	if r.m.State != Queued || r.m.RepairRounds != 1 || r.m.PartIdx != 1 || out.RowID == "B117" {
		t.Fatalf("row %s state %s rounds %d idx %d", out.RowID, r.m.State, r.m.RepairRounds, r.m.PartIdx)
	}
}
