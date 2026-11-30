package state

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// A merge-back conflict is written as a check finding so the next coder
// context.md shows the conflicting files and the rebase instruction (D-150).
func TestMergeBackConflictWritesFinding(t *testing.T) {
	e := newEnv(t)
	e.req("R-t-mb")
	st := e.step("R-t-mb", model.StepBuild, model.StateRunning, model.StageReview)
	ev := Event{Name: "merge_back_conflict", Detail: "real content conflict in: mise.toml",
		FailingTests: []string{"merge-back conflict"}, LogTail: "Conflicting files: mise.toml\nRun: git rebase refs/foreman/base"}
	wantRow(t, e.transition(st, ev).RowID, "S54")
	var tail string
	e.read(`SELECT log_tail FROM findings WHERE scope = ? AND kind = 'check' AND status = 'open'`, []any{st}, &tail)
	if !strings.Contains(tail, "mise.toml") || !strings.Contains(tail, "refs/foreman/base") {
		t.Fatalf("finding log tail %q lacks the conflict files or the base ref", tail)
	}
	if n := e.info(st).Counters["merge_conflict"]; n != 1 {
		t.Errorf("merge_conflict = %d, want 1", n)
	}
}
