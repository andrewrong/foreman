package blueprint

import (
	"errors"
	"testing"
)

func TestBlueprintOwnerDropFromEveryNonTerminal(t *testing.T) {
	d := loadSpec(t)
	for _, st := range d.Blueprint.States.NonTerminal {
		m, ev := scenario(st, "owner_drop", nil)
		out, err := Decide(m, ev)
		if err != nil || out.To != Dropped || out.Machine.DropReason != "why" || out.Machine.OpenAsk {
			t.Errorf("%s: %v %+v", st, err, out)
		}
		ev.Reason = ""
		if _, err := Decide(m, ev); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: drop without a reason: %v", st, err)
		}
	}
}

func TestBlueprintCapsReachExit(t *testing.T) {
	d := loadSpec(t)
	// Every capped event stops at an owner hold once its counter is at the cap.
	for _, c := range allCombos(d) {
		if c.Guard["counter"] != "at_cap" || c.Want == nil || c.Want.Guard["counter"] != "at_cap" {
			continue // a row that does not test the counter (B61: ci_fail with rounds below) is no cap exit
		}
		m, ev := scenario(c.State, c.Event, c.Guard)
		out, err := Decide(m, ev)
		if err != nil || (out.To != HandedOff && out.To != HoldReview && out.To != HoldPrivacy) {
			t.Errorf("%s/%s at cap: %v -> %s", c.State, c.Event, err, out.To)
		}
		if out.Machine.Counters[counterName(c.State, c.Event)] > Cap(counterName(c.State, c.Event)) {
			t.Errorf("%s/%s pushed a counter past its cap", c.State, c.Event)
		}
	}
	r := started(t)
	r.do("silent")
	r.dispatch()
	if out := r.do("silent"); out.RowID != "B30" || r.m.State != HandedOff {
		t.Fatalf("second silence: row %s", out.RowID)
	}
}
