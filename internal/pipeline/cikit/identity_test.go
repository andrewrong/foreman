package cikit

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/spec/model"
)

const sameJob = "on: push\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - run: go test ./...\n"

func twoTestJobs(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.files = map[string]string{"checks.yml": sameJob, "ci-go.yml": sameJob}
	// Only checks.yml#test has a local L0.
	e.cfg = schema.Project{CI: []schema.CICheck{{Name: "test", Workflow: "checks.yml", Job: "test", L0: []string{"go", "test", "./..."}}}}
	return e
}

func failIn(file string, checks ...string) model.Event {
	ev := model.Event{Name: model.EventL1Fail, FailedChecks: checks}
	for range checks {
		ev.FailedWorkflows = append(ev.FailedWorkflows, file)
	}
	return ev
}

func observeAll(t *testing.T, e *env, evs ...model.Event) {
	t.Helper()
	for i, ev := range evs {
		if err := e.k.Observe(context.Background(), e.src(), "R-"+string(rune('1'+i)), ev); err != nil {
			t.Fatal(err)
		}
	}
}

// test:ci-job-identity-observe (D-319): a check name that two workflows share
// is attributed by the workflow of the failing run: ci-go.yml#test failing is
// told as a job without local L0 and never as drift of checks.yml#test; with
// no workflow known and two candidates nothing is attributed (no drift, no
// guess); checks.yml#test failing twice is still drift.
func TestCiJobIdentityObserve(t *testing.T) {
	e := twoTestJobs(t)
	observeAll(t, e, failIn("ci-go.yml", "test"), failIn("ci-go.yml", "test"), failIn("ci-go.yml", "test"))
	if strings.Contains(strings.Join(e.sent, "\n"), "漂移") {
		t.Fatalf("ci-go.yml#test failing is not drift of checks.yml#test: %v", e.sent)
	}
	if len(e.sent) == 0 || !strings.Contains(e.sent[0], "ci-go.yml#test") || strings.Contains(e.sent[0], "checks.yml#test") {
		t.Fatalf("the no-L0 notice names the failing workflow's job: %v", e.sent)
	}

	e = twoTestJobs(t)
	bare := model.Event{Name: model.EventL1Fail, FailedChecks: []string{"test"}}
	observeAll(t, e, bare, bare)
	if strings.Contains(strings.Join(e.sent, "\n"), "漂移") || len(e.sent) != 2 || !strings.Contains(e.sent[0], "无法确定") || !strings.Contains(e.sent[0], "test") {
		t.Fatalf("an ambiguous name is not attributed and not drift: %v", e.sent)
	}
	if strings.Contains(e.sent[0], "没有本地 L0") {
		t.Fatalf("an ambiguous name is not claimed to lack L0: %v", e.sent)
	}

	e = twoTestJobs(t)
	observeAll(t, e, failIn("checks.yml", "test"), failIn("checks.yml", "test"))
	if len(e.sent) != 1 || !strings.Contains(e.sent[0], "漂移") || !strings.Contains(e.sent[0], "checks.yml#test") {
		t.Fatalf("two first-run failures of checks.yml#test are drift: %v", e.sent)
	}
}
