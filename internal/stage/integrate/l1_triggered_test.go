package integrate

import (
	"context"
	"testing"

	"github.com/andrewrong/foreman/internal/forge/ops"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

// D-100 ④: L1 is every check triggered on the head. A workflow that is
// triggered but has not created its jobs yet is waited for; a path-filtered
// workflow that never started has no run and is not; any failure fails L1.
func TestL1WaitsForTriggeredChecks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t)
	green := []ops.CheckRun{{ID: 1, Name: "go", Status: "completed", Conclusion: "success"}}
	for _, c := range []struct {
		name      string
		checks    []ops.CheckRun
		runs      []ops.Run
		wantState ctxmd.L1State
	}{
		{"another workflow is triggered but has no jobs yet", green, []ops.Run{
			{ID: 1, Status: "completed", Conclusion: "success"}, {ID: 2, Status: "queued"}}, ctxmd.L1Pending},
		{"every triggered workflow finished", green, []ops.Run{
			{ID: 1, Status: "completed", Conclusion: "success"}, {ID: 2, Status: "completed", Conclusion: "skipped"}}, ctxmd.L1Pass},
		{"path-filtered workflows never started: only the one run exists", green, []ops.Run{
			{ID: 1, Status: "completed", Conclusion: "success"}}, ctxmd.L1Pass},
		{"a workflow that failed before creating any job", green, []ops.Run{
			{ID: 1, Status: "completed", Conclusion: "success"}, {ID: 2, Status: "completed", Conclusion: "failure"}}, ctxmd.L1Fail},
		{"nothing was triggered", nil, nil, ctxmd.L1Pending},
	} {
		w.gh.runs, w.gh.logs = c.runs, nil
		res, err := ctxmd.ReadL1(ctx, ctxmd.L1Env{Ops: w.env.Ops, Repo: w.env.Repo}, w.l1(c.checks, 1, new([]string)))
		if err != nil || res.State != c.wantState {
			t.Errorf("%s: state %v err %v, want %v", c.name, res.State, err, c.wantState)
		}
	}
}
