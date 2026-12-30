package integrate

import (
	"context"
	"testing"

	"github.com/andrewrong/foreman/internal/forge/ops"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

// test:l1-failed-job-workflow (D-319): two workflows both have a job "test";
// ci-go.yml's fails, checks.yml's passes. The l1_fail event names the
// workflow file of the failing run (matched by check suite), and the text the
// coder is handed labels the job "ci-go.yml#test".
func TestL1FailedJobWorkflow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t)
	w.gh.runs = []ops.Run{
		{ID: 1, WorkflowID: 100, CheckSuiteID: 10, Path: ".github/workflows/checks.yml", Status: "completed", Conclusion: "success", HeadSHA: w.headSHA},
		{ID: 2, WorkflowID: 200, CheckSuiteID: 20, Path: ".github/workflows/ci-go.yml@refs/pull/7/merge", Status: "completed", Conclusion: "failure", HeadSHA: w.headSHA},
	}
	checks := []ops.CheckRun{
		{ID: 11, Name: "test", Status: "completed", Conclusion: "success", HeadSHA: w.headSHA, SuiteID: 10},
		{ID: 21, Name: "test", Status: "completed", Conclusion: "failure", HeadSHA: w.headSHA, SuiteID: 20},
	}
	res, err := ctxmd.ReadL1(ctx, ctxmd.L1Env{Ops: w.env.Ops, Repo: w.env.Repo}, w.l1(checks, 1, new([]string)))
	if err != nil {
		t.Fatal(err)
	}
	ev := res.Event
	if res.State != ctxmd.L1Fail || ev == nil || len(ev.FailedChecks) != 1 || ev.FailedChecks[0] != "test" ||
		len(ev.FailedWorkflows) != 1 || ev.FailedWorkflows[0] != "ci-go.yml" {
		t.Fatalf("state %v event %+v", res.State, ev)
	}
	if ev.LogTail != "L1 check runs failed: ci-go.yml#test" || len(ev.FailingTests) != 1 || ev.FailingTests[0] != "ci-go.yml#test" {
		t.Errorf("handoff text: tail %q tests %v", ev.LogTail, ev.FailingTests)
	}

	// A run without a path leaves the name bare and the workflow unknown.
	w.gh.runs[1].Path = ""
	res, err = ctxmd.ReadL1(ctx, ctxmd.L1Env{Ops: w.env.Ops, Repo: w.env.Repo}, w.l1(checks, 1, new([]string)))
	if err != nil {
		t.Fatal(err)
	}
	if ev = res.Event; ev == nil || ev.LogTail != "L1 check runs failed: test" || len(ev.FailedWorkflows) != 1 || ev.FailedWorkflows[0] != "" {
		t.Errorf("no path: %+v", ev)
	}
}
