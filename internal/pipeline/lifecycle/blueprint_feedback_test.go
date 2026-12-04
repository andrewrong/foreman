package lifecycle

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// A merge conflict that hands the requirement off (B72 repeat, B73 at the cap)
// leaves its text as an open check finding, so the coder a retry starts reads
// the conflict instead of starting blind (D-248).
func TestBlueprintMergeConflictHandoffKeepsFinding(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		setup func(m *blueprint.Machine)
	}{
		{"repeat", func(m *blueprint.Machine) { m.Signatures = []string{"sig1"} }},
		{"at_cap", func(m *blueprint.Machine) { m.RepairRounds = blueprint.RepairCap }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			e := newBPEnv(t)
			e.req("R-f-1", "")
			m := blueprint.New()
			m.State, m.Branch, m.Plan = blueprint.Merging, "foreman/R-f-1", "done"
			tc.setup(&m)
			e.seed("R-f-1", m)
			ev := blueprint.Event{Name: "merge_conflict", Signature: "sig1", Detail: "CONFLICT (content): Merge conflict in README.txt", FailingTests: []string{"base-merge conflict"}}
			out, err := e.bp.Apply(ctx, "R-f-1", ev)
			if err != nil {
				t.Fatal(err)
			}
			if out.To != blueprint.HandedOff {
				t.Fatalf("moved to %s, want handed_off", out.To)
			}
			var n int
			var tail, status string
			e.scan(`SELECT count(*) FROM findings WHERE scope = 'R-f-1/S1' AND kind = 'check'`, &n)
			if n != 1 {
				t.Fatalf("%d check findings, want 1", n)
			}
			e.scan(`SELECT log_tail, status FROM findings WHERE scope = 'R-f-1/S1' AND kind = 'check'`, &tail, &status)
			if status != "open" || !strings.Contains(tail, "Merge conflict in README.txt") {
				t.Errorf("finding status %q log %q", status, tail)
			}
		})
	}
}

// A real content conflict found when the reviewer's approval is merged back
// (merge_back_conflict in reviewing) is a repair like check_fail: the
// requirement goes back to the coder with the conflict as an open check
// finding, no hand-off (D-298). A repeat and the round cap still hand off,
// keeping the finding.
func TestBlueprintMergeBackConflictBriefsCoder(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		setup  func(m *blueprint.Machine)
		wantTo string
	}{
		{"new", func(m *blueprint.Machine) {}, blueprint.Queued},
		{"repeat", func(m *blueprint.Machine) { m.Signatures = []string{"sig1"} }, blueprint.HandedOff},
		{"at_cap", func(m *blueprint.Machine) { m.RepairRounds = blueprint.RepairCap }, blueprint.HandedOff},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			e := newBPEnv(t)
			e.req("R-f-3", "")
			m := blueprint.New()
			m.State, m.Branch, m.Plan = blueprint.Reviewing, "foreman/R-f-3", "done"
			tc.setup(&m)
			e.seed("R-f-3", m)
			ev := blueprint.Event{Name: "merge_back_conflict", Signature: "sig1", Detail: "real content conflict in: job.go",
				FailingTests: []string{"merge-back conflict"}, LogTail: "Run: git rebase refs/foreman/base"}
			out, err := e.bp.Apply(ctx, "R-f-3", ev)
			if err != nil {
				t.Fatal(err)
			}
			if out.To != tc.wantTo {
				t.Fatalf("moved to %s, want %s", out.To, tc.wantTo)
			}
			var tail, status string
			e.scan(`SELECT log_tail, status FROM findings WHERE scope = 'R-f-3/S1' AND kind = 'check'`, &tail, &status)
			if status != "open" || !strings.Contains(tail, "git rebase refs/foreman/base") {
				t.Errorf("finding status %q log %q: want the coder's instruction", status, tail)
			}
		})
	}
}

// A result the program rejects (B21) reaches the coder as the validator's own
// words; the review finding's "the reviewer asked for changes" text would name
// the wrong actor and drop the reason (D-248).
func TestBlueprintBadResultFindingCarriesRawText(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	e.req("R-f-2", "")
	m := blueprint.New()
	m.State, m.Branch, m.Plan = blueprint.Coding, "foreman/R-f-2", "done"
	e.seed("R-f-2", m)
	raw := "L0 commands failed without a waiver: go vet ./..."
	out, err := e.bp.Apply(ctx, "R-f-2", blueprint.Event{Name: "bad_result", Detail: raw})
	if err != nil {
		t.Fatal(err)
	}
	if out.RowID != "B21" {
		t.Fatalf("row %s, want B21", out.RowID)
	}
	var problem, kind string
	e.scan(`SELECT kind, problem FROM findings WHERE scope = 'R-f-2/S1' AND status = 'open'`, &kind, &problem)
	if !strings.Contains(problem, raw) || strings.Contains(problem, "reviewer") {
		t.Errorf("finding (%s) %q: want the validator text %q and no reviewer", kind, problem, raw)
	}
}
