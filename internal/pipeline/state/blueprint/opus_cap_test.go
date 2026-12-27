package blueprint

import "testing"

// D-651: a dispatch that runs the coder on Opus doubles the current budget's
// cap, once.

func opus(e *Event) { e.OpusCoder = true }

func TestBlueprintOpusCapWidenedOnce(t *testing.T) {
	r := newRun(t)
	r.dispatch(opus)
	if r.m.CostCap != 10 || r.m.Raised() {
		t.Fatalf("cap %v raised %v, want 10 and not raised", r.m.CostCap, r.m.Raised())
	}
	r.toChecking()
	r.do("check_fail", func(e *Event) { e.Signature = "a" })
	r.dispatch(opus)
	if r.m.CostCap != 10 {
		t.Fatalf("cap %v after a second Opus round, want 10", r.m.CostCap)
	}
}

// A cap that was already raised, by the owner or automatically, stays.
func TestBlueprintOpusCapLeavesRaisedCap(t *testing.T) {
	r := newRun(t)
	r.m.CostCap, r.m.CostRaises = 10, 1
	r.dispatch(opus)
	if r.m.CostCap != 10 {
		t.Fatalf("cap %v, want the raised 10", r.m.CostCap)
	}
}

// Spend at or over the widened cap: the usual raise applies instead (D-299).
func TestBlueprintOpusCapAtOrBelowSpend(t *testing.T) {
	r := newRun(t)
	r.m.CostByRole["coder"] = 12
	r.dispatch(opus)
	if r.m.CostCap != 17 || r.m.OpusCap {
		t.Fatalf("cap %v opus %v, want the automatic raise to 17 only", r.m.CostCap, r.m.OpusCap)
	}
}

// The next part of a bundle has a budget of its own, widened again when it
// needs Opus, from its own base.
func TestBlueprintOpusCapPerPart(t *testing.T) {
	r := &run{t: t, m: New()}
	r.do("draft_valid", func(e *Event) { e.Branch, e.Parts = "br", 2 })
	r.dispatch(opus)
	r.m.CostByRole["coder"] = 3
	r.toChecking()
	r.do("check_pass")
	r.do("review_approve", func(e *Event) { e.EstLines = 250 })
	if r.m.CostCap != 11 || r.m.OpusCap {
		t.Fatalf("part 2 starts with cap %v opus %v, want 3+8 and unwidened", r.m.CostCap, r.m.OpusCap)
	}
	r.dispatch(func(e *Event) { e.SessionID, e.OpusCoder = "part-2", true })
	if r.m.CostCap != 19 {
		t.Fatalf("part 2 cap %v, want 3+2*8", r.m.CostCap)
	}
}

// set_budget on a widened machine keeps the widening.
func TestBlueprintOpusCapSurvivesSetBudget(t *testing.T) {
	m := New()
	m.OpusCap, m.CostCap, m.BaseCap = true, 10, 10
	out, err := Decide(m, Event{Name: "draft_valid", Branch: "br"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Machine.CostCap != 10 || out.Machine.BaseCap != 10 || out.Machine.Raised() {
		t.Fatalf("cap %v base %v raised %v", out.Machine.CostCap, out.Machine.BaseCap, out.Machine.Raised())
	}
}
