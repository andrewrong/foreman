package ops

import (
	"context"
	"testing"
)

// The deploy gate (keeper, D-136) follows prepush-ci-gate.sh: of the "test"
// runs on a commit only the newest by run id counts, and it must be
// completed/success. Other workflows do not count.
func TestForgeCITestState(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"green":            {`{"workflow_runs":[{"id":5,"name":"test","status":"completed","conclusion":"success"}]}`, CIGreen},
		"newest run wins":  {`{"workflow_runs":[{"id":9,"name":"test","status":"completed","conclusion":"failure"},{"id":5,"name":"test","status":"completed","conclusion":"success"}]}`, CIFailed},
		"rerun then green": {`{"workflow_runs":[{"id":5,"name":"test","status":"completed","conclusion":"failure"},{"id":9,"name":"test","status":"completed","conclusion":"success"}]}`, CIGreen},
		"pending":          {`{"workflow_runs":[{"id":5,"name":"test","status":"in_progress","conclusion":""}]}`, CIPending},
		"other workflow":   {`{"workflow_runs":[{"id":5,"name":"lint","status":"completed","conclusion":"success"}]}`, CINone},
		"no runs":          {`{"workflow_runs":[]}`, CINone},
		"cancelled is red": {`{"workflow_runs":[{"id":5,"name":"test","status":"completed","conclusion":"cancelled"}]}`, CIFailed},
	} {
		r := newRig(t, false)
		r.f.routes[runsPath] = route{body: tc.body}
		got, err := r.o.CITestState(context.Background(), call(), repo(), "abc")
		if err != nil || got != tc.want {
			t.Errorf("%s: %q, %v; want %q", name, got, err, tc.want)
		}
		if n := r.f.count(runsPath + "?head_sha=abc"); n != 1 {
			t.Errorf("%s: runs queried by head_sha %d times (log %v)", name, n, r.f.log)
		}
	}
	r := newRig(t, false)
	r.f.routes[runsPath] = route{status: 500, body: `{"message":"boom"}`}
	if got, err := r.o.CITestState(context.Background(), call(), repo(), "abc"); err == nil {
		t.Fatalf("a server error must not read as a state, got %q", got)
	}
}
