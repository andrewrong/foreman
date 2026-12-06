package blueprint

import (
	"slices"
	"testing"
)

// inReview returns a run waiting on the reviewer's result.
func inReview(t *testing.T) *run {
	r := started(t)
	r.toChecking()
	r.do("check_pass")
	r.want(Reviewing)
	return r
}

// overCost puts the run over its cap after the automatic raise (D-299), so the next gate holds.
func overCost(r *run) { r.m.CostRaises = 1; r.m.CostByRole["coder"] = r.m.CostCap + 1 }

func TestBlueprintReviewerBadResultRetriesTwiceThenAsksOwner(t *testing.T) {
	r := inReview(t)
	for i := 1; i <= 2; i++ {
		out := r.do("bad_result")
		if out.RowID != "B54" || r.m.State != Reviewing || r.m.Counters["bad_result"] != i ||
			!slices.Contains(out.Effects, "create_run:reviewer") {
			t.Fatalf("retry %d: row %s state %s count %d effects %v", i, out.RowID, r.m.State, r.m.Counters["bad_result"], out.Effects)
		}
	}
	out := r.do("bad_result")
	if out.RowID != "B55" || r.m.State != HoldReview || r.m.Hold != "review" || !r.m.OpenAsk {
		t.Fatalf("third bad result: row %s state %s hold %q ask %v", out.RowID, r.m.State, r.m.Hold, r.m.OpenAsk)
	}
	if r.m.Counters["bad_result"] != 2 || !slices.Contains(out.Effects, "create_owner_ask") || hasPrefixEffect(out.Effects, "create_run:") {
		t.Fatalf("the ask carries the count and starts nothing: counters %v effects %v", r.m.Counters, out.Effects)
	}
	r.reject("owner_raise_cost", func(e *Event) { e.Amount = 99 })
}

func TestBlueprintReviewerRetryChecksCost(t *testing.T) {
	r := inReview(t)
	r.do("bad_result")
	overCost(r)
	out := r.do("bad_result")
	if out.RowID != "B58" || r.m.State != HoldCost || hasPrefixEffect(out.Effects, "create_run:") || r.m.Counters["bad_result"] != 1 {
		t.Fatalf("row %s state %s effects %v counters %v", out.RowID, r.m.State, out.Effects, r.m.Counters)
	}
	if r.m.ResumeStage != Reviewing || !slices.Contains(out.Effects, "create_owner_ask") {
		t.Fatalf("resume %q effects %v", r.m.ResumeStage, out.Effects)
	}
	out = r.do("owner_raise_cost", func(e *Event) { e.Amount = r.m.CostCap + 10 })
	if out.RowID != "B92" || r.m.State != Reviewing || !slices.Contains(out.Effects, "resume:reviewing") {
		t.Fatalf("raise: row %s state %s effects %v", out.RowID, r.m.State, out.Effects)
	}
}

func TestBlueprintHoldReviewContinueRestartsReviewer(t *testing.T) {
	hold := func() *run {
		r := inReview(t)
		r.do("bad_result")
		r.do("bad_result")
		r.do("bad_result")
		r.want(HoldReview)
		return r
	}
	r := hold()
	r.do("deadline_passed")
	if r.m.Counters["hold_reminders"] != 1 || r.last.RowID != "B95" || r.m.State != HoldReview {
		t.Fatalf("reminder: row %s counters %v", r.last.RowID, r.m.Counters)
	}
	out := r.do("owner_continue")
	if out.RowID != "B98" || r.m.State != Reviewing || r.m.OpenAsk || r.m.Hold != "" ||
		r.m.Counters["bad_result"] != 0 || !slices.Contains(out.Effects, "create_run:reviewer") {
		t.Fatalf("continue: row %s state %s counters %v effects %v", out.RowID, r.m.State, r.m.Counters, out.Effects)
	}
	r = hold()
	overCost(r)
	out = r.do("owner_continue")
	if out.RowID != "B100" || r.m.State != HoldCost || r.m.ResumeStage != Reviewing || hasPrefixEffect(out.Effects, "create_run:") {
		t.Fatalf("continue over cost: row %s state %s effects %v", out.RowID, r.m.State, out.Effects)
	}
	r = hold()
	if out := r.do("owner_drop", func(e *Event) { e.Reason = "enough" }); out.To != Dropped {
		t.Fatalf("drop: %s", out.To)
	}
}

func TestBlueprintInfraResumeRechecksCost(t *testing.T) {
	r := inReview(t)
	r.do("infra")
	if r.m.State != Waiting || r.m.ResumeStage != Checking {
		t.Fatalf("state %s resume %q", r.m.State, r.m.ResumeStage)
	}
	overCost(r)
	r.do("deadline_passed")
	r.want(Checking)
	out := r.do("check_pass")
	if out.RowID != "B41" || r.m.State != HoldCost || hasPrefixEffect(out.Effects, "create_run:") {
		t.Fatalf("row %s state %s effects %v", out.RowID, r.m.State, out.Effects)
	}
}
