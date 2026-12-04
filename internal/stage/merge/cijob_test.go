package merge

import (
	"context"
	"testing"

	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:merge-requires-ci-job-success (D-296): the merge reads L1 on the head again,
// and a CI job named by a verify=ci acceptance item must have concluded success
// there. A green head without that job is l1_fail and nothing is merged; with the
// job green the merge goes ahead.
func TestMergeRequiresCiJobSuccess(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, map[string]string{"c.txt": "c\n"})
	w.gh.checks = []ops.CheckRun{{ID: 1, Name: "unit", Status: "completed", Conclusion: "success"}}
	r := w.req()
	r.CIJobs = []string{"test-pg"}
	res, err := Run(ctx, w.env, r)
	if err != nil || eventName(res.Event) != model.EventL1Fail || len(res.Event.FailedChecks) != 1 || res.Event.FailedChecks[0] != "test-pg" {
		t.Fatalf("job absent: %+v err %v, want l1_fail naming test-pg", res.Event, err)
	}
	if len(w.gh.merges) != 0 {
		t.Fatal("merged although the CI job of an acceptance item did not succeed")
	}
	w.gh.checks = append(w.gh.checks, ops.CheckRun{ID: 2, Name: "test-pg", Status: "completed", Conclusion: "success"})
	res, err = Run(ctx, w.env, r)
	if err != nil || eventName(res.Event) != model.EventMerged {
		t.Fatalf("job green: %+v err %v, want merged", res.Event, err)
	}
}
