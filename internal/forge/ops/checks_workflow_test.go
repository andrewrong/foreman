package ops

import (
	"context"
	"testing"
)

// test:forge-checks-job-workflow (D-319): the runs carry the workflow file
// path, and the jobs read through the Actions fallback carry their run's check
// suite, so a job joins to its workflow file even when two workflows share a
// job name.
func TestForgeChecksJobWorkflow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, false)
	r.f.routes[checksPath] = route{status: 403, body: forbidden}
	r.f.routes[runsPath] = route{body: `{"workflow_runs":[` +
		`{"id":11,"name":"CI","path":".github/workflows/checks.yml","check_suite_id":900,"head_sha":"abc"},` +
		`{"id":12,"name":"CI","path":".github/workflows/ci-go.yml","check_suite_id":901,"head_sha":"abc"}]}`}
	r.f.routes["GET /repos/acme/widgets/actions/runs/11/jobs"] = route{body: `{"total_count":1,"jobs":[{"id":1,"run_id":11,"name":"test","status":"completed","conclusion":"success","head_sha":"abc"}]}`}
	r.f.routes["GET /repos/acme/widgets/actions/runs/12/jobs"] = route{body: `{"total_count":1,"jobs":[{"id":2,"run_id":12,"name":"test","status":"completed","conclusion":"failure","head_sha":"abc"}]}`}
	runs, err := r.o.RunsList(ctx, call(), repo(), RunsFilter{HeadSHA: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	cs, err := r.o.ChecksForRef(ctx, call(), repo(), "abc")
	if err != nil || len(cs) != 2 {
		t.Fatalf("checks %+v, %v", cs, err)
	}
	pathOf := map[int64]string{}
	for _, run := range runs {
		pathOf[run.CheckSuiteID] = run.Path
	}
	if got := pathOf[cs[1].SuiteID]; got != ".github/workflows/ci-go.yml" || cs[1].Conclusion != "failure" {
		t.Errorf("failing job joins to %q (checks %+v, runs %+v)", got, cs, runs)
	}
	if got := pathOf[cs[0].SuiteID]; got != ".github/workflows/checks.yml" {
		t.Errorf("passing job joins to %q", got)
	}
}
