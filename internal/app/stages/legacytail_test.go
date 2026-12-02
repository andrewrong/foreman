package stages

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/sched"
)

// test:resumed-fix-step-shows-merge-instruction (D-197): a fix step queued by an
// earlier foreman carries the old "git rebase refs/foreman/base" log as its
// last failure. The brief the coder gets from it names the merge of the default
// tip, so the old instruction (a no-op) never reaches the coder after a resume.
func TestResumedFixStepShowsMergeInstruction(t *testing.T) {
	old := "Real content conflict: the requirement branch does not merge with the default branch, which moved on.\n" +
		"Conflicting files: cmd/ot/a_test.go, cmd/ot/b_test.go\n" +
		"The current target is in your repository as the ref refs/foreman/base. There is no remote and you cannot fetch.\n" +
		"Run: git rebase refs/foreman/base\n" +
		"Resolve the conflicts so that both sides' intent is kept, finish the rebase, and make sure the checks still pass."
	in := briefInput(sched.Brief{LastFailure: &sched.Failure{FailingTests: []string{"base-merge conflict"}, LogTail: old}})
	got := in.LastFailure.LogTail
	if !strings.Contains(got, "git merge refs/foreman/default") || strings.Contains(got, "rebase refs/foreman/base") {
		t.Fatalf("coder would see:\n%s", got)
	}
	if !strings.Contains(got, "cmd/ot/a_test.go, cmd/ot/b_test.go") {
		t.Errorf("file list lost:\n%s", got)
	}
	// A rebase instruction that is not about the default branch is untouched
	// (the review stage's step-onto-requirement-branch conflict).
	other := "Real content conflict: this step's changes do not apply onto the requirement branch.\nConflicting files: x.go\nRun: git rebase refs/foreman/base"
	if got := modernConflictTail(other); got != other {
		t.Errorf("unrelated log rewritten:\n%s", got)
	}
}
