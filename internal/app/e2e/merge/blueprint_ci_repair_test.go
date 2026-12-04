package merge

import (
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// test:blueprint-ci-repair-moves-pr-head (D-293): review approved and merged the
// step back, then CI fails on the PR head; the coder's repair commit (same
// step id) must become the PR head, CI must run on that new head, and the
// merge is pinned to it. Before D-293 the merge-back skipped the repair because
// the step id was already merged and the PR kept the failing head.
func TestBlueprintCiRepairMovesPrHead(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	failHead := ""
	var seen []string
	s.Gh.Set(func() {
		s.Gh.Plan = func(head string, _ int) CiOutcome {
			if failHead == "" {
				failHead = head
			}
			if len(seen) == 0 || seen[len(seen)-1] != head {
				seen = append(seen, head)
			}
			if head == failHead {
				return CiOutcome{Conclusion: "failure", Log: "=== RUN   TestSumIntegration\n--- FAIL: TestSumIntegration (0.00s)\nFAIL\n"}
			}
			return CiOutcome{Conclusion: "success"}
		}
	})
	s.Q.Push("coder", CoderCommits("implement Sum", OkFiles()))
	s.Q.Push("coder", CoderCommits("repair CI", map[string]string{"notes.txt": "ci repaired\n"}))
	s.Finish()
	s.Gh.Set(func() {
		if s.Bp() != "done" || len(s.Gh.Merges) != 1 {
			t.Fatalf("state %s merges %+v", s.Bp(), s.Gh.Merges)
		}
		got := s.Gh.Merges[0]["sha"]
		if failHead == "" || got == "" || got == failHead {
			t.Errorf("merged sha %q, failing head %q: the repair never became the PR head", got, failHead)
		}
		if len(seen) < 2 || seen[len(seen)-1] != got {
			t.Errorf("CI heads seen %v, want a run on the merged head %q after the failing one", seen, got)
		}
	})
}
