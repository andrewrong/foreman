package ops

import (
	"context"
	"testing"
)

// test:forge-run-number-attempt (D-267): RunsList carries run_number and
// run_attempt, so a caller can pick the newest run of a push and trust a rerun
// only once its attempt count has grown.
func TestForgeRunNumberAttempt(t *testing.T) {
	t.Parallel()
	r := newRig(t, false)
	r.f.routes[runsPath] = route{body: `{"workflow_runs":[{"id":9,"name":"test","run_number":42,"run_attempt":2,"status":"completed","conclusion":"success"}]}`}
	runs, err := r.o.RunsList(context.Background(), call(), repo(), RunsFilter{HeadSHA: "abc", PerPage: 30})
	if err != nil || len(runs) != 1 {
		t.Fatalf("RunsList = %+v, %v", runs, err)
	}
	if runs[0].RunNumber != 42 || runs[0].RunAttempt != 2 {
		t.Fatalf("run number/attempt = %d/%d, want 42/2", runs[0].RunNumber, runs[0].RunAttempt)
	}
}
