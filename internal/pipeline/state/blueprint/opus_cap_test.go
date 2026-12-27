package blueprint

import "testing"

// D-651: a coder session that starts on Opus doubles the current budget's cap,
// once.

// opusStarted dispatches and then records that the session started on Opus.
func (r *run) opusStarted(opts ...func(*Event)) {
	r.dispatch(opts...)
	r.m.Launched("opus", "high", true)
}

func TestBlueprintOpusCapWidenedOnce(t *testing.T) {
	r := newRun(t)
	r.opusStarted()
	if r.m.CostCap != 10 || r.m.Raised() {
		t.Fatalf("cap %v raised %v, want 10 and not raised", r.m.CostCap, r.m.Raised())
	}
	r.toChecking()
	r.do("check_fail", func(e *Event) { e.Signature = "a" })
	r.opusStarted()
	if r.m.CostCap != 10 {
		t.Fatalf("cap %v after a second Opus round, want 10", r.m.CostCap)
	}
}

// A cap that was already raised, by the owner or automatically, stays.
func TestBlueprintOpusCapLeavesRaisedCap(t *testing.T) {
	r := newRun(t)
	r.m.CostCap, r.m.CostRaises = 10, 1
	r.opusStarted()
	if r.m.CostCap != 10 {
		t.Fatalf("cap %v, want the raised 10", r.m.CostCap)
	}
}

// Spend at or over the widened cap: the usual raise applies instead (D-299).
func TestBlueprintOpusCapAtOrBelowSpend(t *testing.T) {
	r := newRun(t)
	r.m.CostByRole["coder"] = 12
	r.opusStarted()
	if r.m.CostCap != 17 || r.m.OpusCap {
		t.Fatalf("cap %v opus %v, want the automatic raise to 17 only", r.m.CostCap, r.m.OpusCap)
	}
}

// A widened cap that was never raised reads as not raised, whatever the float
// sum of the part's base gives, so the automatic raise (D-299) still applies; a
// real raise on top of it is still seen.
func TestBlueprintOpusCapWidenedIsNotRaised(t *testing.T) {
	r := newRun(t)
	r.m.CostBase, r.m.CostCap, r.m.BaseCap = 3.1414, 3.1414+15, 15
	r.opusStarted()
	if r.m.Raised() {
		t.Fatalf("cap %v base %v+%v reads as raised", r.m.CostCap, r.m.CostBase, r.m.BaseCap)
	}
	r.m.CostCap += 5
	if !r.m.Raised() {
		t.Fatalf("a raise to %v is not seen", r.m.CostCap)
	}
}

// The next part of a bundle has a budget of its own, widened again when it
// needs Opus, from its own base.
func TestBlueprintOpusCapPerPart(t *testing.T) {
	r := &run{t: t, m: New()}
	r.do("draft_valid", func(e *Event) { e.Branch, e.Parts = "br", 2 })
	r.opusStarted()
	r.m.CostByRole["coder"] = 3
	r.toChecking()
	r.do("check_pass")
	r.do("review_approve", func(e *Event) { e.EstLines = 250 })
	if r.m.CostCap != 11 || r.m.OpusCap {
		t.Fatalf("part 2 starts with cap %v opus %v, want 3+8 and unwidened", r.m.CostCap, r.m.OpusCap)
	}
	r.opusStarted(func(e *Event) { e.SessionID = "part-2" })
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
