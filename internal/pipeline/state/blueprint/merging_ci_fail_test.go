package blueprint

import (
	"slices"
	"testing"
)

// inMerging returns a run whose CI passed and whose merge stage is running.
func inMerging(t *testing.T) *run {
	r := started(t)
	r.toChecking()
	r.do("check_pass")
	r.do("review_approve")
	r.do("ci_pass")
	r.want(Merging)
	return r
}

// test:blueprint-merging-ci-fail (D-446): the merge stage re-reads L1 and a real
// failure (l1_fail, ci_fail in the machine) is repaired like one in ci_wait:
// a new signature goes back to the coder with the failure as a finding, a seen
// signature or the spent budget hands off with the finding kept; it is never
// the "unexpected event" hand-off (B35).
func TestBlueprintMergingCiFail(t *testing.T) {
	t.Run("new signature below the cap is repaired", func(t *testing.T) {
		r := inMerging(t)
		out := r.do("ci_fail", sig("ci-m"))
		if r.m.State != Queued || r.m.NextSession != "repair" || r.m.RepairRounds != 1 {
			t.Fatalf("row %s state %s next %q rounds %d, want queued for a repair", out.RowID, r.m.State, r.m.NextSession, r.m.RepairRounds)
		}
		if !slices.Contains(out.Effects, "add_findings:check") || slices.Contains(out.Effects, "notify_handoff") {
			t.Fatalf("effects %v", out.Effects)
		}
		if d := r.dispatch(); d.Mode != "repair" || r.m.RepairKind != "ci_fail" {
			t.Fatalf("dispatch mode %q kind %q, want a repair for ci_fail", d.Mode, r.m.RepairKind)
		}
		// the repair passes every stage again (inv6)
		r.toChecking()
		r.do("check_pass")
		r.do("review_approve")
		r.want(CIWait)
	})
	t.Run("seen signature hands off", func(t *testing.T) {
		r := inMerging(t)
		r.m.Signatures = append(r.m.Signatures, "ci-m")
		out := r.do("ci_fail", sig("ci-m"))
		r.want(HandedOff)
		if !slices.Contains(out.Effects, "add_findings:check") || !slices.Contains(out.Effects, "notify_handoff") {
			t.Fatalf("effects %v", out.Effects)
		}
	})
	t.Run("spent budget gets the one extra round, then hands off", func(t *testing.T) {
		r := inMerging(t)
		r.m.RepairRounds = RepairCap
		r.do("ci_fail", sig("ci-m"))
		r.want(Queued)
		if r.m.RepairRounds != RepairCap {
			t.Fatalf("repair rounds %d: the extra round must not count", r.m.RepairRounds)
		}
		r.dispatch()
		r.toChecking()
		r.do("check_pass")
		r.do("review_approve")
		r.do("ci_pass")
		r.do("ci_fail", sig("ci-n"))
		r.want(HandedOff)
	})
}
