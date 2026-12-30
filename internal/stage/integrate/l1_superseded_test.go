package integrate

import (
	"context"
	"testing"

	"github.com/andrewrong/foreman/internal/forge/ops"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

// D-100 ④: only the latest attempt of each workflow counts. Both workflows
// have a job named "test"; check runs are matched to attempts by check suite.
func TestL1VerdictIgnoresSupersededAttempt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t)
	job := func(id int64, conclusion string) ops.CheckRun {
		return ops.CheckRun{ID: id, Name: "test", Status: "completed", Conclusion: conclusion, HeadSHA: w.headSHA, SuiteID: id * 10}
	}
	run := func(id, workflow int64, conclusion string) ops.Run {
		return ops.Run{ID: id, WorkflowID: workflow, CheckSuiteID: id * 10, Status: "completed", Conclusion: conclusion, HeadSHA: w.headSHA}
	}
	read := func() ctxmd.L1Result {
		checks, err := w.env.Ops.ChecksForRef(ctx, ops.Call{}, w.env.Repo, w.headSHA)
		if err != nil {
			t.Fatal(err)
		}
		res, err := ctxmd.ReadL1(ctx, ctxmd.L1Env{Ops: w.env.Ops, Repo: w.env.Repo}, w.l1(checks, 1, new([]string)))
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	a1, a2, b := job(1, "failure"), job(2, "success"), job(3, "success")
	w.gh.runs = []ops.Run{run(1, 100, "failure"), run(2, 100, "success"), run(3, 200, "success")}
	w.gh.checks = []ops.CheckRun{a1, a2, b}
	if res := read(); res.State != ctxmd.L1Pass {
		t.Fatalf("superseded failed attempt must not count: state %v", res.State)
	}
	// Workflow A's newest attempt fails: only that job is named.
	a3 := job(4, "failure")
	w.gh.runs = []ops.Run{run(1, 100, "failure"), run(2, 100, "success"), run(4, 100, "failure"), run(3, 200, "success")}
	w.gh.checks = []ops.CheckRun{a1, a2, a3, b}
	res := read()
	if res.State != ctxmd.L1Fail || res.Event == nil || len(res.Event.FailingTests) != 1 || res.Event.FailingTests[0] != "test" {
		t.Fatalf("newest attempt failed: state %v event %+v", res.State, res.Event)
	}
	if got := res.Event.LogTail; got != "L1 check runs failed: test" {
		t.Errorf("finding must name only the current failure: %q", got)
	}
}
