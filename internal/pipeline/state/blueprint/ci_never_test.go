package blueprint

import (
	"slices"
	"testing"
	"time"
)

// D-362 1: a ci_wait deadline that finds no check run for the head is not an
// extension of a running CI. The first one waits one more bound (the CI may
// start late); the second hands off.
func TestBlueprintCiNeverStartedWaitsOnceThenHandsOff(t *testing.T) {
	r := started(t)
	r.m.State = CIWait
	out := r.do("deadline_passed")
	r.want(CIWait)
	if out.Deadline != 35*time.Minute || !slices.Contains(out.Effects, "extend_deadline") || r.m.Counters["ci_never"] != 1 {
		t.Fatalf("row %s deadline %v effects %v counters %v: want one more 35m wait and ci_never=1", out.RowID, out.Deadline, out.Effects, r.m.Counters)
	}
	if r.m.Counters["ci_extensions"] != 0 {
		t.Fatalf("a missing CI is not a running one: ci_extensions %d", r.m.Counters["ci_extensions"])
	}
	out = r.do("deadline_passed")
	r.want(HandedOff)
	if !slices.Contains(out.Effects, "notify_handoff") {
		t.Fatalf("effects %v: want the hand-off notice", out.Effects)
	}
}

// A CI verdict (or a repair) clears the count, so the next ci_wait gets its own wait.
func TestBlueprintCiNeverStartedCountResetsWithTheVerdict(t *testing.T) {
	r := started(t)
	r.m.State = CIWait
	r.do("deadline_passed")
	r.do("ci_pass")
	r.want(Merging)
	if r.m.Counters["ci_never"] != 0 {
		t.Fatalf("ci_never %d after ci_pass", r.m.Counters["ci_never"])
	}
}
