package blueprint

import (
	"slices"
	"testing"
)

// D-298: merge_back_conflict is the reviewer stage's real content conflict with
// the requirement branch; it repairs like check_fail and shares its counter.
func TestBlueprintMergeBackConflictRepairsInReviewing(t *testing.T) {
	r := inReview(t)
	out := r.do("merge_back_conflict", sig("c1"))
	if r.m.State != Queued || r.m.NextSession != "repair" || r.m.RepairRounds != 1 {
		t.Fatalf("row %s state %s next %q rounds %d", out.RowID, r.m.State, r.m.NextSession, r.m.RepairRounds)
	}
	if !slices.Contains(out.Effects, "add_findings:check") || slices.Contains(out.Effects, "notify_handoff") {
		t.Fatalf("effects %v: want the check finding and no hand-off", out.Effects)
	}
	r.dispatch(func(e *Event) { e.SessionID = "s2" })
	r.toChecking()
	r.do("check_pass")
	r.do("merge_back_conflict", sig("c1"))
	r.want(HandedOff) // the same conflict again is not retried
}

func TestBlueprintMergeBackConflictAtCapHandsOff(t *testing.T) {
	r := inReview(t)
	r.m.RepairRounds = RepairCap
	out := r.do("merge_back_conflict", sig("c1"))
	r.want(HandedOff)
	if !slices.Contains(out.Effects, "add_findings:check") || !slices.Contains(out.Effects, "notify_handoff") {
		t.Fatalf("effects %v", out.Effects)
	}
}

// D-298: whatever the stage, a hand-off caused by a real content conflict is
// retried through the coder (merge the default branch, resolve), never by
// running check on the unchanged head, which hits the same conflict, finds the
// rounds at the cap and hands off again.
func TestBlueprintConflictRetryStartsCoder(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state string
		event string
	}{
		{"merge_back_in_reviewing", Reviewing, "merge_back_conflict"},
		{"check_conflict", Checking, "check_fail"},
		{"merge_conflict", Merging, "merge_conflict"},
	} {
		for _, head := range []string{"h-moved", ""} {
			t.Run(tc.name+"/head="+head, func(t *testing.T) {
				r := started(t)
				r.m.State, r.m.RepairRounds = tc.state, RepairCap
				r.do(tc.event, sig("a"), func(e *Event) { e.Conflict = true })
				r.want(HandedOff)
				out := r.do("owner_continue", func(e *Event) { e.Head = head })
				if r.m.State != Queued || r.m.NextSession != "repair" || r.m.RepairRounds >= RepairCap {
					t.Fatalf("row %s state %s next %q rounds %d: want the coder with a fresh round", out.RowID, r.m.State, r.m.NextSession, r.m.RepairRounds)
				}
				if slices.Contains(out.Effects, "start_check") {
					t.Fatalf("effects %v: check must not run on the unchanged head", out.Effects)
				}
			})
		}
	}
}

// D-362 4: a pull request that stopped being mergeable while CI runs is
// repaired through the coder like a conflict found at the merge (B71-B73).
func TestBlueprintMergeConflictInCiWaitRepairs(t *testing.T) {
	r := started(t)
	r.m.State = CIWait
	r.m.Counters["ci_extensions"] = 3
	out := r.do("merge_conflict", sig("c1"), func(e *Event) { e.Conflict = true })
	if r.m.State != Queued || r.m.NextSession != "repair" || r.m.RepairRounds != 1 || r.m.Counters["ci_extensions"] != 0 {
		t.Fatalf("row %s state %s next %q rounds %d ext %d", out.RowID, r.m.State, r.m.NextSession, r.m.RepairRounds, r.m.Counters["ci_extensions"])
	}
	if !slices.Contains(out.Effects, "add_findings:check") || slices.Contains(out.Effects, "notify_handoff") {
		t.Fatalf("effects %v: want the conflict as a check finding and no hand-off", out.Effects)
	}
	r.m.State = CIWait
	r.do("merge_conflict", sig("c1"))
	r.want(HandedOff) // the same conflict again is not retried

	r = started(t)
	r.m.State, r.m.RepairRounds = CIWait, RepairCap
	if out := r.do("merge_conflict", sig("c2")); r.m.State != HandedOff || !slices.Contains(out.Effects, "notify_handoff") {
		t.Fatalf("at the cap: row %s state %s", out.RowID, r.m.State)
	}
}

// A hand-off that is not a conflict keeps D-243's rows.
func TestBlueprintNonConflictRetryUnchanged(t *testing.T) {
	r := handedOff(t)
	if out := r.do("owner_continue", func(e *Event) { e.Head = "h10" }); out.RowID != "B97" {
		t.Fatalf("row %s, want B97", out.RowID)
	}
}
