package integrate

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:l1-ci-job-verifies-acceptance (D-296): a verify=ci acceptance item passes
// only when the CI job it names concluded success on the pull request head. The
// whole of L1 green is not enough: a job that never ran, or was skipped, leaves
// the item unproven and is l1_fail naming the job, which takes the normal CI
// repair path. A failing named job fails L1 as any failing job does.
func TestL1CiJobVerifiesAcceptance(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	if res, err := Run(ctx, w.env, w.req(false, 0)); err != nil || res.PR != 7 { // round 1 opens the PR
		t.Fatalf("round 1: %+v err %v", res, err)
	}
	job := func(name, conclusion string) ops.CheckRun {
		return ops.CheckRun{ID: int64(len(name)), Name: name, Status: "completed", Conclusion: conclusion, HeadSHA: w.headSHA}
	}
	for _, c := range []struct {
		name   string
		checks []ops.CheckRun
		want   string
		detail string
	}{
		{"the named job succeeded", []ops.CheckRun{job("unit", "success"), job("test-pg", "success")}, model.EventL1Pass, ""},
		{"a matrix job of the name succeeded", []ops.CheckRun{job("unit", "success"), job("test-pg (16)", "success")}, model.EventL1Pass, ""},
		{"the named job never ran", []ops.CheckRun{job("unit", "success")}, model.EventL1Fail, "test-pg"},
		{"the named job was skipped", []ops.CheckRun{job("unit", "success"), job("test-pg", "skipped")}, model.EventL1Fail, "test-pg"},
		{"the named job failed", []ops.CheckRun{job("unit", "success"), job("test-pg", "failure")}, model.EventL1Fail, "test-pg"},
	} {
		w.gh.checks = c.checks
		r := w.req(false, 7)
		r.CIJobs = []string{"test-pg"}
		res, err := Run(ctx, w.env, r)
		if err != nil || res.Event == nil || res.Event.Name != c.want {
			t.Errorf("%s: %+v err %v, want %s", c.name, res.Event, err, c.want)
			continue
		}
		if c.want == model.EventL1Fail && (!strings.Contains(res.Event.LogTail, c.detail) || len(res.Event.FailedChecks) == 0 || res.Event.FailedChecks[0] != c.detail) {
			t.Errorf("%s: the failure must name the CI job: %+v", c.name, res.Event)
		}
	}
	w.gh.checks = []ops.CheckRun{job("unit", "success")} // without CI items L1 is judged as before
	if res, err := Run(ctx, w.env, w.req(false, 7)); err != nil || res.Event == nil || res.Event.Name != model.EventL1Pass {
		t.Errorf("no CI items: %+v err %v, want l1_pass", res.Event, err)
	}
}

// test:l1-ci-workflow-name-proves-acceptance (D-435): a verify=ci item may name
// the workflow instead of its job; a successful run of that workflow on the head
// proves it, and a name that matches neither lists the check runs actually seen.
func TestL1CiWorkflowNameProvesAcceptance(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	if res, err := Run(ctx, w.env, w.req(false, 0)); err != nil || res.PR != 7 {
		t.Fatalf("round 1: %+v err %v", res, err)
	}
	web := ops.CheckRun{ID: 3, Name: "web", Status: "completed", Conclusion: "success", HeadSHA: w.headSHA}
	w.gh.checks = []ops.CheckRun{web}
	run := func(name, conclusion string) []ops.Run {
		return []ops.Run{{ID: 90, Name: name, Status: "completed", Conclusion: conclusion, HeadSHA: w.headSHA, Event: "pull_request"}}
	}
	for _, c := range []struct {
		name string
		runs []ops.Run
		ci   string
		want string
	}{
		{"workflow name proves", run("ci-web", "success"), "ci-web", model.EventL1Pass},
		{"job name still proves", run("ci-web", "success"), "web", model.EventL1Pass},
		{"unknown name fails", run("ci-web", "success"), "ci-api", model.EventL1Fail},
	} {
		w.gh.runs = c.runs
		r := w.req(false, 7)
		r.CIJobs = []string{c.ci}
		res, err := Run(ctx, w.env, r)
		if err != nil || res.Event == nil || res.Event.Name != c.want {
			t.Errorf("%s: %+v err %v, want %s", c.name, res.Event, err, c.want)
			continue
		}
		if c.want == model.EventL1Fail && (!strings.Contains(res.Event.LogTail, "ci-api") || !strings.Contains(res.Event.LogTail, "web")) {
			t.Errorf("%s: the failure must list the names seen: %q", c.name, res.Event.LogTail)
		}
	}
}
