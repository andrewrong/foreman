package blueprint

import "testing"

// test:blueprint-mechanical-repeat-keeps-repairing (D-454 4): a failure whose
// finding carries an exact instruction (a vacuous -run selector) does not hand
// off on a repeated signature while repair rounds remain; the same repeat
// without the instruction still does, and the round cap still bounds it.
func TestBlueprintMechanicalRepeatKeepsRepairing(t *testing.T) {
	mech := func(e *Event) { e.Mechanical = true }
	r := started(t)
	r.toChecking()
	r.do("check_fail", sig("acceptance-A5"), mech)
	r.dispatch()
	r.toChecking()
	out := r.do("check_fail", sig("acceptance-A5"), mech)
	if r.m.State != Queued || r.m.NextSession != "repair" || r.m.RepairRounds != 2 {
		t.Fatalf("row %s state %s rounds %d: a mechanical repeat with a round left must go back to the coder", out.RowID, r.m.State, r.m.RepairRounds)
	}
	r.dispatch()
	r.toChecking()
	r.do("check_fail", sig("acceptance-A5"), mech)
	r.want(HandedOff) // the cap still bounds it

	plain := started(t)
	plain.toChecking()
	plain.do("check_fail", sig("acceptance-A5"))
	plain.dispatch()
	plain.toChecking()
	plain.do("check_fail", sig("acceptance-A5"))
	plain.want(HandedOff)
}
