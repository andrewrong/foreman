package blueprint

import (
	"slices"
	"testing"
)

// D-299: the first cost breach of a requirement raises the cap by itself (the
// same amount an owner raise sets); only the second one stops and asks.

func TestBlueprintFirstCostBreachAutoRaises(t *testing.T) {
	r := newRun(t)
	r.m.CostByRole["coder"] = 5.55
	out := r.do("dispatch")
	if out.RowID != "B06" || r.m.State != Coding || r.m.OpenAsk || r.m.Hold != "" {
		t.Fatalf("dispatch: row %s state %s ask %v hold %q", out.RowID, r.m.State, r.m.OpenAsk, r.m.Hold)
	}
	if !slices.Contains(out.Effects, "auto_raise_cost") || !slices.Contains(out.Effects, "create_run:coder(mode=next_session)") ||
		slices.Contains(out.Effects, "create_owner_ask") {
		t.Fatalf("effects %v", out.Effects)
	}
	if r.m.CostCap != 10.55 || r.m.CostRaises != 1 {
		t.Fatalf("cap %v raises %d, want 10.55 and 1", r.m.CostCap, r.m.CostRaises)
	}

	// The same holds at the other gates: check_pass over the cap goes to the reviewer.
	r = started(t)
	r.toChecking()
	r.m.CostByRole["coder"] = 5.5
	out = r.do("check_pass")
	if out.RowID != "B40" || r.m.State != Reviewing || r.m.CostCap != 10.5 || r.m.OpenAsk ||
		!slices.Contains(out.Effects, "auto_raise_cost") || !slices.Contains(out.Effects, "create_run:reviewer") {
		t.Fatalf("check_pass: row %s state %s cap %v effects %v", out.RowID, r.m.State, r.m.CostCap, out.Effects)
	}
}

func TestBlueprintSecondCostBreachHoldsAndAsks(t *testing.T) {
	r := newRun(t)
	r.m.CostByRole["coder"] = 5.55
	r.dispatch()
	r.toChecking()
	r.m.CostByRole["coder"] = 11 // over the raised cap 10.55
	out := r.do("check_pass")
	if out.RowID != "B41" || r.m.State != HoldCost || !r.m.OpenAsk || r.m.Hold != "cost" ||
		!slices.Contains(out.Effects, "create_owner_ask") || slices.Contains(out.Effects, "auto_raise_cost") || hasPrefixEffect(out.Effects, "create_run:") {
		t.Fatalf("row %s state %s ask %v effects %v", out.RowID, r.m.State, r.m.OpenAsk, out.Effects)
	}
	if r.m.CostCap != 10.55 {
		t.Fatalf("cap changed to %v", r.m.CostCap)
	}
	r.do("owner_raise_cost", func(e *Event) { e.Amount = r.m.RaisedCap() })
	if r.m.CostRaises != 2 || r.m.CostCap != 16 {
		t.Fatalf("after the manual raise: raises %d cap %v", r.m.CostRaises, r.m.CostCap)
	}
}

// A requirement the owner already raised before D-299 (cap above the default,
// no counter) counts as raised: its next breach asks.
func TestBlueprintCostBreachAfterEarlierManualRaiseAsks(t *testing.T) {
	r := newRun(t)
	r.m.CostCap = 10
	r.m.CostByRole["coder"] = 10.5
	out := r.do("dispatch")
	if out.RowID != "B03" || r.m.State != HoldCost || !r.m.OpenAsk {
		t.Fatalf("row %s state %s ask %v", out.RowID, r.m.State, r.m.OpenAsk)
	}
}
