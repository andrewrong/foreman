package ops

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

// test:forge-ci-conclusion-classes (D-196): every conclusion GitHub documents has a class, and the
// "test" workflow state follows it: success is green, failure/timed_out/cancelled/startup_failure
// and neutral/skipped are not green, stale/action_required/a value from the future are pending (not
// yet a result), never green.
func TestForgeCiConclusionClasses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		conclusion string
		class      ConclusionClass
		ci         string
	}{
		{"success", ConclPass, CIGreen},
		{"neutral", ConclPass, CIFailed},
		{"skipped", ConclPass, CIFailed},
		{"failure", ConclFail, CIFailed},
		{"timed_out", ConclFail, CIFailed},
		{"cancelled", ConclFail, CIFailed},
		{"startup_failure", ConclFail, CIFailed},
		{"action_required", ConclAction, CIPending},
		{"stale", ConclWaiting, CIPending},
		{"", ConclWaiting, CIPending},
		{"flaky_maybe", ConclUnknown, CIPending},
	} {
		if got := ClassifyConclusion(tc.conclusion); got != tc.class {
			t.Errorf("ClassifyConclusion(%q) = %d, want %d", tc.conclusion, got, tc.class)
		}
		r := newRig(t, false)
		r.f.routes[runsPath] = route{body: `{"workflow_runs":[{"id":5,"name":"test","status":"completed","conclusion":"` + tc.conclusion + `"}]}`}
		got, err := r.o.CITestState(context.Background(), call(), repo(), "abc")
		if err != nil || got != tc.ci {
			t.Errorf("CITestState with conclusion %q = %q, %v; want %q", tc.conclusion, got, err, tc.ci)
		}
	}
}

// test:forge-unknown-conclusion-warns-once (D-196): a conclusion value the code does not know is
// logged at WARN once per value, however often it is read.
func TestForgeUnknownConclusionWarnsOnce(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	r := newRig(t, false)
	r.f.routes[runsPath] = route{body: `{"workflow_runs":[{"id":5,"name":"test","status":"completed","conclusion":"brand_new"}]}`}
	for range 3 {
		if _, err := r.o.RunsList(context.Background(), call(), repo(), RunsFilter{HeadSHA: "abc", PerPage: 30}); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(buf.String(), "brand_new"); n != 1 || !strings.Contains(buf.String(), "level=WARN") {
		t.Errorf("log has %d mentions of the unknown value, want one WARN:\n%s", n, buf.String())
	}
}

// test:forge-runs-list-pagination (D-196): RunsList follows the Link header, so a failed run on page
// 2 of a head with many runs is seen; a Limit reads the first page only (the latest-run lookup).
func TestForgeRunsListPagination(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, false)
	next := `<http://x/repos/acme/widgets/actions/runs?page=2>; rel="next"`
	r.f.routes[runsPath] = route{body: `{"total_count":2,"workflow_runs":[{"id":1,"status":"completed","conclusion":"success"}]}`,
		hdr: map[string]string{"Link": next}, page2: &route{body: `{"total_count":2,"workflow_runs":[{"id":2,"status":"completed","conclusion":"failure"}]}`}}
	runs, err := r.o.RunsList(ctx, call(), repo(), RunsFilter{HeadSHA: "abc", PerPage: 100})
	if err != nil || len(runs) != 2 || runs[1].Conclusion != "failure" {
		t.Fatalf("RunsList = %+v, %v", runs, err)
	}
	runs, err = r.o.RunsList(ctx, call(), repo(), RunsFilter{Event: "push", PerPage: 1, Limit: 1})
	if err != nil || len(runs) != 1 || runs[0].ID != 1 {
		t.Fatalf("RunsList with Limit = %+v, %v", runs, err)
	}
}
