package integrate

import (
	"context"
	"testing"

	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/spec/model"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

// test:l1-base-red (D-449): an l1_fail whose every failed job also failed on
// the default branch carries base_red, so the machine waits for the base
// instead of spending a repair round. The rerun count doubles as the marker:
// 1 = the transient rerun is spent, 2 = a base_red wait began, 3 = the one
// rerun after the base turned green is spent.
func TestL1BaseRed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	failedRun := []ops.Run{{ID: 41, Status: "completed", Conclusion: "failure", HeadSHA: "h"}}
	const realLog = "=== RUN TestSum\n--- FAIL: TestSum (0.00s)\nFAIL\n"
	cases := []struct {
		name       string
		job        string // the failing job of the head
		reruns     int
		baseRed    bool
		wantState  ctxmd.L1State
		wantBase   bool
		wantMarked int
		wantReruns int
	}{
		{"first base-red failure after the rerun", "ci", 1, true, ctxmd.L1Fail, true, 1, 0},
		{"still red on the next reading", "ci", 2, true, ctxmd.L1Fail, true, 0, 0},
		{"base turned green: one rerun, no event", "ci", 2, false, ctxmd.L1Rerun, false, 1, 1},
		{"failure after that rerun is ordinary", "ci", 3, false, ctxmd.L1Fail, false, 0, 0},
		{"job not red on the base is ordinary", "lint", 1, true, ctxmd.L1Fail, false, 0, 0},
		{"base red again after the green rerun", "ci", 3, true, ctxmd.L1Fail, true, 0, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.gh.runs, w.gh.logs = failedRun, map[int64]string{1: realLog}
			var marked []string
			req := w.l1([]ops.CheckRun{failedJob(1, c.job, "failure")}, c.reruns, &marked)
			conclusion := "success"
			if c.baseRed {
				conclusion = "failure"
			}
			w.gh.baseRun = &ops.Run{ID: 9, Status: "completed", Conclusion: conclusion, Event: "push", HeadBranch: "main", HeadSHA: "basesha"}
			w.gh.baseChecks = []ops.CheckRun{failedJob(2, "ci", conclusion)}
			req.BaseRun = w.gh.baseRun
			res, err := ctxmd.ReadL1(ctx, ctxmd.L1Env{Ops: w.env.Ops, Repo: w.env.Repo}, req)
			if err != nil || res.State != c.wantState {
				t.Fatalf("state %v err %v, want %v", res.State, err, c.wantState)
			}
			if len(marked) != c.wantMarked || w.reruns() != c.wantReruns {
				t.Errorf("marked %v reruns %d, want %d and %d", marked, w.reruns(), c.wantMarked, c.wantReruns)
			}
			if c.wantState == ctxmd.L1Rerun {
				if res.Event != nil {
					t.Errorf("a rerun gives no event: %+v", res.Event)
				}
				return
			}
			if res.Event == nil || res.Event.Name != model.EventL1Fail || res.Event.BaseRed != c.wantBase {
				t.Errorf("event %+v, want l1_fail with base_red=%v", res.Event, c.wantBase)
			}
		})
	}
}
