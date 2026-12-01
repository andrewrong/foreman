package merge

import (
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// test:update-branch-conflict-reaches-fix-step (D-191): the base changed the
// line the PR changed, so GitHub's update-branch answers 422 "merge conflict
// between base and head". That is merge_conflict (S58): the integrate step
// waits for a fix step, and update-branch is not asked again every Tick.
func TestUpdateBranchConflictReachesFixStep(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.F.PushMain(map[string]string{"README.txt": readme("first", "last")}, "add readme")
	s.Q.Push("coder", CoderCommits("edit readme", map[string]string{"sum.go": SumGo, "sum_test.go": SumTst,
		"README.txt": readme("pr edit", "last")}))
	s.AtStep(Step2, "queued", "merge", "", 80)
	s.F.PushMain(map[string]string{"README.txt": readme("main edit", "last")}, "main edits the same line")
	s.Until(40, "S58 fired", func() bool { return s.Count("S58") > 0 })

	if st, _, reason := s.StepPos(Step2); st != "waiting" || reason != "fix" {
		t.Errorf("step is %s/%s, want waiting/fix", st, reason)
	}
	if got := s.Gh.Count(updatePath); got != 1 {
		t.Errorf("update-branch called %d times, want 1", got)
	}
	if len(s.Gh.Merges) != 0 {
		t.Errorf("merged despite the conflict: %+v", s.Gh.Merges)
	}
	if n := s.Count("S91"); n != 0 {
		t.Errorf("%d tick_error rows: the 422 must not be a handler error", n)
	}
}
