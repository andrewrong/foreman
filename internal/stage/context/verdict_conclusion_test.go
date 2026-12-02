package context

import (
	"testing"

	"github.com/andrewrong/foreman/internal/forge/ops"
)

// test:ci-verdict-conclusion-classes (D-196): the L1 verdict of every conclusion class, for a check
// run and for a workflow run that created no job: success/neutral/skipped pass; failure, timed_out,
// cancelled and startup_failure fail; action_required asks for a person; stale and a value not known
// yet are pending, never a pass; a failure beats a still-running job, a person's approval does not.
func TestCiVerdictConclusionClasses(t *testing.T) {
	check := func(conclusion string) []ops.CheckRun {
		return []ops.CheckRun{{ID: 1, Name: "build", Status: "completed", Conclusion: conclusion}}
	}
	run := func(conclusion string) []ops.Run {
		return []ops.Run{{ID: 1, WorkflowID: 1, Name: "ci", Status: "completed", Conclusion: conclusion}}
	}
	for c, want := range map[string]string{
		"success": "pass", "neutral": "pass", "skipped": "pass",
		"failure": "fail", "timed_out": "fail", "cancelled": "fail", "startup_failure": "fail",
		"action_required": "action_required",
		"stale":           "pending", "": "pending", "something_new": "pending",
	} {
		if got := Verdict(check(c), nil); got != want {
			t.Errorf("check run %q: %s, want %s", c, got, want)
		}
		if got := Verdict(nil, run(c)); got != want {
			t.Errorf("workflow run %q: %s, want %s", c, got, want)
		}
	}
	running := []ops.CheckRun{{ID: 2, Name: "slow", Status: "in_progress"}}
	if got := Verdict(append(check("failure"), running...), nil); got != "fail" {
		t.Errorf("a failure with a job still running: %s, want fail", got)
	}
	if got := Verdict(append(check("success"), running...), run("action_required")); got != "action_required" {
		t.Errorf("approval needed while a job runs: %s, want action_required", got)
	}
}
