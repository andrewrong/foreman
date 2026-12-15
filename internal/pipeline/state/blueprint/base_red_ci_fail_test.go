package blueprint

import (
	"slices"
	"testing"
	"time"
)

func baseRed(e *Event) { e.BaseRed = true }

// test:blueprint-base-red-ci-fail (D-449): a ci_fail whose failing checks are
// also red on the default branch is not the coder's fault: from ci_wait and from
// merging it waits (waiting, reason base_red, resume ci_wait) and consumes
// neither a repair round nor the extra round, and the coder gets nothing.
func TestBlueprintBaseRedCiFail(t *testing.T) {
	enter := map[string]func(*testing.T) *run{
		"ci_wait": func(t *testing.T) *run {
			r := started(t)
			r.toChecking()
			r.do("check_pass")
			r.do("review_approve")
			r.want(CIWait)
			return r
		},
		"merging": inMerging,
	}
	for from, setup := range enter {
		t.Run("from "+from+" no round is consumed", func(t *testing.T) {
			r := setup(t)
			out := r.do("ci_fail", sig("ci-b"), baseRed)
			r.want(Waiting)
			if r.m.Reason != "base_red" || r.m.ResumeStage != CIWait {
				t.Fatalf("row %s reason %q resume %q, want base_red resuming ci_wait", out.RowID, r.m.Reason, r.m.ResumeStage)
			}
			if r.m.RepairRounds != 0 || r.m.Counters["ci_extra_round"] != 0 || r.m.NextSession == "repair" || r.m.RepairKind != "" {
				t.Fatalf("rounds %d extra %d next %q kind %q: nothing may be consumed", r.m.RepairRounds, r.m.Counters["ci_extra_round"], r.m.NextSession, r.m.RepairKind)
			}
			if slices.Contains(out.Effects, "inc:repair_rounds") || slices.Contains(out.Effects, "add_findings:check") || slices.Contains(out.Effects, "notify_handoff") {
				t.Fatalf("effects %v: the coder must not be sent anything", out.Effects)
			}
			if slices.Contains(r.m.Signatures, "ci-b") {
				t.Fatalf("signatures %v: a base failure is not a failure the coder has seen", r.m.Signatures)
			}
			if got := BoundOf(r.m, 0); got != 15*time.Minute {
				t.Fatalf("bound %v, want 15m", got)
			}
			r.do("deadline_passed")
			r.want(CIWait)
		})
	}
	t.Run("spent repair budget is not touched either", func(t *testing.T) {
		r := inMerging(t)
		r.m.RepairRounds = RepairCap
		r.m.Counters["ci_extra_round"] = 1
		r.do("ci_fail", sig("ci-b"), baseRed)
		r.want(Waiting)
		if r.m.RepairRounds != RepairCap || r.m.Counters["ci_extra_round"] != 1 {
			t.Fatalf("rounds %d extra %d", r.m.RepairRounds, r.m.Counters["ci_extra_round"])
		}
	})
	t.Run("a base that stays red hands off after the wait budget", func(t *testing.T) {
		r := inMerging(t)
		for i := 0; i < Cap("base_red_waits"); i++ {
			r.do("ci_fail", baseRed)
			r.want(Waiting)
			r.do("deadline_passed")
			r.want(CIWait)
		}
		out := r.do("ci_fail", baseRed)
		r.want(HandedOff)
		if !slices.Contains(out.Effects, "notify_handoff") {
			t.Fatalf("effects %v", out.Effects)
		}
	})
	t.Run("an ordinary ci_fail is unchanged", func(t *testing.T) {
		r := inMerging(t)
		out := r.do("ci_fail", sig("ci-o"))
		if r.m.State != Queued || r.m.RepairRounds != 1 || !slices.Contains(out.Effects, "add_findings:check") {
			t.Fatalf("row %s state %s rounds %d", out.RowID, r.m.State, r.m.RepairRounds)
		}
	})
}
