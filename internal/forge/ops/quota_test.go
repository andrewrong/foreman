package ops

import (
	"context"
	"testing"
)

// test:base-red-quota-is-not-red (D-684): a default branch whose jobs GitHub
// refused for billing reasons is not red: no hook, the merge gate stays open. A
// job that ran its steps, or one the token cannot annotate, stays red.
func TestBaseRedQuotaIsNotRed(t *testing.T) {
	const note = `[{"annotation_level":"failure","message":"The job was not started because recent account payments have failed or your spending limit needs to be increased."}]`
	for name, c := range map[string]struct {
		job   string
		note  route
		isRed bool
	}{
		"refused for billing":    {`{"id":7,"conclusion":"failure","steps":[]}`, route{body: note}, false},
		"ran its steps":          {`{"id":7,"conclusion":"failure","steps":[{"name":"go test"}]}`, route{body: note}, true},
		"annotations not shared": {`{"id":7,"conclusion":"failure","steps":[]}`, route{status: 403, body: `{"message":"Resource not accessible by personal access token"}`}, true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, true)
			setupPoll(r)
			r.f.routes[runsPath] = route{body: runsSplitSha, etag: `"rs"`}
			r.f.routes["GET /repos/acme/widgets/commits/s1/check-runs"] = route{body: `{"check_runs":[{"id":7,"name":"ci","status":"completed","conclusion":"failure"}]}`}
			r.f.routes["GET /repos/acme/widgets/actions/jobs/7"] = route{body: c.job}
			r.f.routes["GET /repos/acme/widgets/check-runs/7/annotations"] = c.note
			hooked := false
			r.o.OnBaseRed(repo(), func(context.Context, Call, BaseRed) error { hooked = true; return nil })
			res := pollBase(t, r)
			rd, _ := r.m.Get(baseRepo)
			if (res.BaseRed != nil) != c.isRed || hooked != c.isRed || (rd.Capacity == 0) != c.isRed {
				t.Errorf("red %+v hook %v health %+v, want red %v", res.BaseRed, hooked, rd, c.isRed)
			}
		})
	}
}
