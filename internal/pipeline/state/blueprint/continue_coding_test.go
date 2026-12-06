package blueprint

import (
	"slices"
	"testing"
)

// coderHandedOff is a requirement whose coder session reported a foreman defect
// (B33): the coder never produced an accepted result.
func coderHandedOff(t *testing.T) *run {
	r := started(t)
	r.do("foreman_defect", func(e *Event) { e.Detail = "A1 verify cannot pass" })
	r.want(HandedOff)
	return r
}

// TestBlueprintContinueFromCodingResumesCoder (D-291): foreman continue after a
// hand-off from coding goes back to coding, not to checking: whatever the head
// says, B102 queues a coder session that resumes the last one. The hand-off
// rows of coding keep the session's reason as a finding for that brief.
func TestBlueprintContinueFromCodingResumesCoder(t *testing.T) {
	for _, head := range []string{"h1", "h-moved"} {
		r := coderHandedOff(t)
		if r.last.RowID != "B33" || !slices.Contains(r.last.Effects, "add_findings:check") {
			t.Fatalf("B33 effects %v: the reason must reach the next coder as a finding", r.last.Effects)
		}
		out := r.do("owner_continue", func(e *Event) { e.Head = head })
		if out.RowID != "B102" || r.m.State != Queued || r.m.NextSession != "continue" || r.m.PostHandoff || r.m.Hold != "" {
			t.Fatalf("head %s: row %s %+v", head, out.RowID, r.m)
		}
		if slices.Contains(out.Effects, "start_check") {
			t.Errorf("head %s: continue started a check: %v", head, out.Effects)
		}
		d := r.dispatch()
		if d.Mode != "continue" || d.Session != r.m.SessionIDs[0] || !slices.Contains(d.Effects, "create_run:coder(mode=next_session)") {
			t.Errorf("head %s: dispatch %+v", head, d)
		}
	}
}

// TestBlueprintContinueFromCodingKeepsCostCap (D-283, D-291): the queued
// requirement goes through dispatch, whose cost guard stops a coder run that the
// cap does not allow.
func TestBlueprintContinueFromCodingKeepsCostCap(t *testing.T) {
	r := coderHandedOff(t)
	r.do("owner_continue", func(e *Event) { e.Head = "h-moved" })
	r.m.CostRaises = 1 // D-299: the first breach is raised by itself
	r.m.CostByRole["coder"] = r.m.CostCap + 1
	if out := r.do("dispatch"); out.To != HoldCost {
		t.Fatalf("dispatch over the cap went to %s (row %s)", out.To, out.RowID)
	}
}
