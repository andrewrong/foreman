package blueprint

import (
	"slices"
	"testing"
)

// spentRounds returns a run in ci_wait whose two general repair rounds were
// used by a check failure and a review request (R-optdesk-107).
func spentRounds(t *testing.T) *run {
	r := started(t)
	r.toChecking()
	r.do("check_fail", sig("check-a"))
	r.dispatch()
	r.toChecking()
	r.do("check_pass")
	r.do("review_changes", sig("review-b"))
	r.dispatch()
	r.toChecking()
	r.do("check_pass")
	r.do("review_approve")
	r.want(CIWait)
	if r.m.RepairRounds != RepairCap {
		t.Fatalf("repair rounds %d, want the cap", r.m.RepairRounds)
	}
	return r
}

// test:blueprint-ci-fail-new-signature-extra-round (D-304): the first CI failure
// whose signature the coder has not been given is repaired even when the general
// repair budget is spent: the requirement goes back to the coder, with the CI
// failure as a check finding, and is not handed off.
func TestBlueprintCiFailNewSignatureExtraRound(t *testing.T) {
	r := spentRounds(t)
	out := r.do("ci_fail", sig("ci-c"))
	if r.m.State != Queued || r.m.NextSession != "repair" {
		t.Fatalf("row %s state %s next %q, want queued for a repair", out.RowID, r.m.State, r.m.NextSession)
	}
	if !slices.Contains(out.Effects, "add_findings:check") || slices.Contains(out.Effects, "notify_handoff") {
		t.Fatalf("effects %v: want the CI failure as a finding and no hand-off", out.Effects)
	}
	if r.m.RepairRounds != RepairCap {
		t.Fatalf("repair rounds %d: the extra round must not push the general budget over its cap", r.m.RepairRounds)
	}
	if d := r.dispatch(); d.Mode != "repair" || r.m.RepairKind != "ci_fail" {
		t.Fatalf("dispatch mode %q kind %q, want a fresh repair for ci_fail", d.Mode, r.m.RepairKind)
	}
	// the repair is checked, reviewed and CI-watched in full again (inv6)
	r.toChecking()
	r.do("check_pass")
	r.do("review_approve")
	r.want(CIWait)
}

// test:blueprint-ci-fail-repeat-signature-after-extra-round (D-304): the same
// CI signature again still hands off, and so does a new one once the extra round
// is used: the extra round is one, never open-ended.
func TestBlueprintCiFailRepeatSignatureAfterExtraRound(t *testing.T) {
	for name, signature := range map[string]string{"same signature": "ci-c", "another new signature": "ci-d"} {
		t.Run(name, func(t *testing.T) {
			r := spentRounds(t)
			r.do("ci_fail", sig("ci-c"))
			r.dispatch()
			r.toChecking()
			r.do("check_pass")
			r.do("review_approve")
			out := r.do("ci_fail", sig(signature))
			r.want(HandedOff)
			if !slices.Contains(out.Effects, "notify_handoff") || !slices.Contains(out.Effects, "add_findings:check") {
				t.Fatalf("effects %v", out.Effects)
			}
		})
	}
}

// test:blueprint-ci-fail-seen-signature-at-cap-hands-off (D-304): a CI signature
// the coder was already given hands off at the cap as before; no extra round is
// granted for it.
func TestBlueprintCiFailSeenSignatureAtCapHandsOff(t *testing.T) {
	r := spentRounds(t)
	r.m.Signatures = append(r.m.Signatures, "ci-c")
	out := r.do("ci_fail", sig("ci-c"))
	r.want(HandedOff)
	if !slices.Contains(out.Effects, "notify_handoff") {
		t.Fatalf("effects %v", out.Effects)
	}
}

// test:blueprint-ci-fail-after-owner-continue-no-extra-round (D-304): after the
// owner's continue (post_handoff) any failure goes straight back to hand-off
// (D-223 4): the extra round is for the first pass only.
func TestBlueprintCiFailAfterOwnerContinueNoExtraRound(t *testing.T) {
	r := spentRounds(t)
	r.m.PostHandoff = true
	r.do("ci_fail", sig("ci-c"))
	r.want(HandedOff)
}
