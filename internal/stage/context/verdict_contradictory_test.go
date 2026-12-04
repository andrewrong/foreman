package context

import (
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/forge/ops"
)

// test:ci-verdict-contradictory-check-run (D-308): the forge once returned a check run as in_progress
// with a conclusion and completed_at set; that run finished, so its conclusion decides. A failure in
// that state fails the verdict; an in_progress run with no conclusion stays pending.
func TestCiVerdictContradictoryCheckRun(t *testing.T) {
	done := time.Date(2026, 12, 5, 0, 19, 50, 0, time.UTC)
	green := ops.CheckRun{ID: 1, Name: "build", Status: "completed", Conclusion: "success", CompletedAt: done}
	stale := func(conclusion string, at time.Time) ops.CheckRun {
		return ops.CheckRun{ID: 2, Name: "gitleaks", Status: "in_progress", Conclusion: conclusion, CompletedAt: at}
	}
	workflow := []ops.Run{{ID: 1, WorkflowID: 1, Name: "hygiene", Status: "completed", Conclusion: "success"}}
	for name, tc := range map[string]struct {
		check ops.CheckRun
		want  string
	}{
		"success with completed_at":       {stale("success", done), "pass"},
		"failure with completed_at":       {stale("failure", done), "fail"},
		"no conclusion":                   {stale("", time.Time{}), "pending"},
		"conclusion without completed_at": {stale("success", time.Time{}), "pending"},
		"completed_at without conclusion": {stale("", done), "pending"},
	} {
		if got := Verdict([]ops.CheckRun{green, tc.check}, workflow); got != tc.want {
			t.Errorf("%s: verdict %s, want %s", name, got, tc.want)
		}
	}
	if got := failedChecks([]ops.CheckRun{green, stale("failure", done)}); len(got) != 1 || got[0] != "gitleaks" {
		t.Errorf("failed checks %v, want [gitleaks]", got)
	}
}
