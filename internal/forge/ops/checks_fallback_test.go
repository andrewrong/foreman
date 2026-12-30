package ops

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/forge/client"
)

const (
	checksPath = "GET /repos/acme/widgets/commits/abc/check-runs"
	forbidden  = `{"message":"Resource not accessible by personal access token"}`
	runsFor    = `{"workflow_runs":[{"id":11,"name":"ci","check_suite_id":900,"head_sha":"abc"},{"id":12,"name":"lint","check_suite_id":901,"head_sha":"abc"}]}`
)

func setupJobs(r *rig) {
	r.f.routes[runsPath] = route{body: runsFor}
	r.f.routes["GET /repos/acme/widgets/actions/runs/11/jobs"] = route{body: `{"total_count":2,"jobs":[` +
		`{"id":101,"run_id":11,"name":"build","status":"completed","conclusion":"success","head_sha":"abc","completed_at":"2026-12-05T01:02:03Z"},` +
		`{"id":102,"run_id":11,"name":"test","status":"in_progress","conclusion":"","head_sha":"abc"}]}`}
	r.f.routes["GET /repos/acme/widgets/actions/runs/12/jobs"] = route{body: `{"total_count":1,"jobs":[` +
		`{"id":201,"run_id":12,"name":"vet","status":"completed","conclusion":"failure","head_sha":"abc"}]}`}
}

// test:forge-checks-jobs-fallback (D-317): a 403 on check-runs (a fine-grained
// PAT on a private repository) makes ChecksForRef read Actions jobs of the
// runs of that head sha and return them as check runs.
func TestForgeChecksJobsFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, false)
	r.f.routes[checksPath] = route{status: 403, body: forbidden}
	setupJobs(r)

	cs, err := r.o.ChecksForRef(ctx, call(), repo(), "abc")
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 3 {
		t.Fatalf("checks = %+v", cs)
	}
	want := []CheckRun{
		{ID: 101, Name: "build", Status: "completed", Conclusion: "success", HeadSHA: "abc", SuiteID: 900},
		{ID: 102, Name: "test", Status: "in_progress", HeadSHA: "abc", SuiteID: 900},
		{ID: 201, Name: "vet", Status: "completed", Conclusion: "failure", HeadSHA: "abc", SuiteID: 901},
	}
	for i, w := range want {
		g := cs[i]
		if g.ID != w.ID || g.Name != w.Name || g.Status != w.Status || g.Conclusion != w.Conclusion || g.HeadSHA != w.HeadSHA || g.SuiteID != w.SuiteID {
			t.Errorf("check %d = %+v, want %+v", i, g, w)
		}
	}
	if cs[0].CompletedAt.IsZero() || !cs[1].CompletedAt.IsZero() {
		t.Errorf("CompletedAt = %v / %v", cs[0].CompletedAt, cs[1].CompletedAt)
	}
	if !strings.Contains(strings.Join(r.f.log, " "), "head_sha=abc") {
		t.Errorf("runs not filtered by head sha: %v", r.f.log)
	}

	// The repository is remembered: the next call skips the refused check-runs.
	r.f.reset()
	if _, err := r.o.ChecksForRef(ctx, call(), repo(), "abc"); err != nil {
		t.Fatal(err)
	}
	if n := r.f.count(checksPath); n != 0 {
		t.Errorf("check-runs asked again %d times: %v", n, r.f.log)
	}
}

func TestForgeChecksNoFallbackWhenReadable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, false)
	r.f.routes[checksPath] = route{body: `{"total_count":1,"check_runs":[{"id":5,"name":"ci","status":"completed","conclusion":"success"}]}`}
	setupJobs(r)
	cs, err := r.o.ChecksForRef(ctx, call(), repo(), "abc")
	if err != nil || len(cs) != 1 || cs[0].ID != 5 {
		t.Fatalf("checks = %+v, %v", cs, err)
	}
	if n := r.f.count(runsPath) + r.f.count("GET /repos/acme/widgets/actions/runs/"); n != 0 {
		t.Errorf("actions called %d times: %v", n, r.f.log)
	}
}

func TestForgeChecksRateLimit403KeepsError(t *testing.T) {
	t.Parallel()
	r := newRig(t, false)
	r.f.routes[checksPath] = route{status: 403, body: `{"message":"You have exceeded a secondary rate limit"}`, hdr: map[string]string{"Retry-After": "30"}}
	setupJobs(r)
	_, err := r.o.ChecksForRef(context.Background(), call(), repo(), "abc")
	var sl client.SecondaryLimited
	if !errors.As(err, &sl) {
		t.Fatalf("err = %v", err)
	}
	if n := r.f.count(runsPath); n != 0 {
		t.Errorf("fell back on a rate limit: %v", r.f.log)
	}
}

func TestForgeForbiddenErrorNamesPath(t *testing.T) {
	t.Parallel()
	r := newRig(t, false)
	r.f.routes[checksPath] = route{status: 403, body: forbidden}
	// Actions is forbidden too: the error the caller gets names the failing request.
	r.f.routes[runsPath] = route{status: 403, body: forbidden}
	_, err := r.o.ChecksForRef(context.Background(), call(), repo(), "abc")
	var ua client.Unauthorized
	if !errors.As(err, &ua) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "/repos/acme/widgets/actions/runs") {
		t.Errorf("message = %q", err.Error())
	}
}
