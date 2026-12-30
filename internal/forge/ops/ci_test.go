package ops

import (
	"context"
	"testing"
)

// The deploy gate (keeper, D-136) follows prepush-ci-gate.sh: of the "test"
// runs on a commit only the newest by run id counts, and it must be
// completed/success. Other workflows do not count.
func TestForgeCITestState(t *testing.T) {
	t.Parallel()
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

// test:ci-workflows-gate (D-171): a project whose CI is several workflows is
// green only when every named workflow's newest run succeeded; any failure
// wins over a pending one, a pending over a missing one.
func TestCiWorkflowsGate(t *testing.T) {
	t.Parallel()
	const checks = `{"id":5,"name":"checks","status":"completed","conclusion":"success"}`
	for name, tc := range map[string]struct{ body, want string }{
		"all green":      {`{"workflow_runs":[` + checks + `,{"id":6,"name":"ci-go","status":"completed","conclusion":"success"}]}`, CIGreen},
		"one missing":    {`{"workflow_runs":[` + checks + `]}`, CINone},
		"one pending":    {`{"workflow_runs":[` + checks + `,{"id":6,"name":"ci-go","status":"queued","conclusion":""}]}`, CIPending},
		"one failed":     {`{"workflow_runs":[` + checks + `,{"id":6,"name":"ci-go","status":"completed","conclusion":"failure"}]}`, CIFailed},
		"failed beats":   {`{"workflow_runs":[{"id":4,"name":"checks","status":"in_progress","conclusion":""},{"id":6,"name":"ci-go","status":"completed","conclusion":"failure"}]}`, CIFailed},
		"unnamed ignore": {`{"workflow_runs":[` + checks + `,{"id":6,"name":"ci-go","status":"completed","conclusion":"success"},{"id":7,"name":"ci-web","status":"completed","conclusion":"failure"}]}`, CIGreen},
	} {
		r := newRig(t, false)
		r.f.routes[runsPath] = route{body: tc.body}
		got, err := r.o.CIWorkflowsState(context.Background(), call(), repo(), "abc", []string{"checks", "ci-go"})
		if err != nil || got != tc.want {
			t.Errorf("%s: %q, %v; want %q", name, got, err, tc.want)
		}
	}
}

// test:onboard-ci-status-uses-project-workflows (D-463): the onboarding
// rehearsal judges the commit by the workflows the project actually has,
// whatever their names: every workflow's newest run must be green.
func TestOnboardCiStatusUsesProjectWorkflows(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ body, want string }{
		"non-test name green":    {`{"workflow_runs":[{"id":5,"name":"ci","status":"completed","conclusion":"success"}]}`, CIGreen},
		"non-test name red":      {`{"workflow_runs":[{"id":5,"name":"ci","status":"completed","conclusion":"failure"}]}`, CIFailed},
		"rerun green":            {`{"workflow_runs":[{"id":5,"name":"ci","status":"completed","conclusion":"failure"},{"id":9,"name":"ci","status":"completed","conclusion":"success"}]}`, CIGreen},
		"two workflows one red":  {`{"workflow_runs":[{"id":5,"name":"ci","status":"completed","conclusion":"success"},{"id":6,"name":"lint","status":"completed","conclusion":"failure"}]}`, CIFailed},
		"two workflows pending":  {`{"workflow_runs":[{"id":5,"name":"ci","status":"completed","conclusion":"success"},{"id":6,"name":"lint","status":"queued","conclusion":""}]}`, CIPending},
		"two workflows all good": {`{"workflow_runs":[{"id":5,"name":"ci","status":"completed","conclusion":"success"},{"id":6,"name":"lint","status":"completed","conclusion":"success"}]}`, CIGreen},
		"no runs":                {`{"workflow_runs":[]}`, CINone},
	} {
		r := newRig(t, false)
		r.f.routes[runsPath] = route{body: tc.body}
		got, err := r.o.CIProjectState(context.Background(), call(), repo(), "abc")
		if err != nil || got != tc.want {
			t.Errorf("%s: %q, %v; want %q", name, got, err, tc.want)
		}
	}
}
