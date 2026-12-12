package check

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

const sumPkg = "example.test/sum"

// baseTests is the seed of the default branch: TestSum fails there already.
const baseTests = `package sum

import "testing"

func TestSum(t *testing.T) {
	t.Parallel()
	if Sum(1, 2) != 3 {
		t.Fatal("Sum(1, 2) != 3")
	}
}

func TestAlways(t *testing.T) {}
`

// fakeRouting stands in for the application's side of D-105.
type fakeRouting struct {
	healthy  bool // the health record says the base passed
	noExcuse bool // MainFailed refuses to excuse the step
	issues   []Issue
	main     []MainFailure
	asked    []string // BaseHealthy arguments
}

func (f *fakeRouting) Issue(is Issue) { f.issues = append(f.issues, is) }
func (f *fakeRouting) BaseHealthy(sha string) bool {
	f.asked = append(f.asked, sha)
	return f.healthy
}
func (f *fakeRouting) MainFailed(_ context.Context, m MainFailure) bool {
	f.main = append(f.main, m)
	return !f.noExcuse
}

// brokenBase is a world whose default branch already fails TestSum.
func brokenBase(t *testing.T) (*world, *fakeRouting) {
	t.Helper()
	w := newWorldSeeded(t, nil, map[string]string{"sum.go": sumGo("a - b"), "sum_test.go": baseTests})
	fr := &fakeRouting{}
	w.env.Routing = fr
	return w, fr
}

func (w *world) baseRerunDirExists() bool {
	_, err := os.Stat(filepath.Join(w.root, "runs", "r1", "base"))
	return err == nil
}

// test:failure-routing (D-105): each kind of failure goes to its handler. An
// environment-class log is an infra event and an issue, never check_fail; a
// failure that is on the base too does not fail the step and is reported once
// as a main-branch failure; only the tests that pass on the base fail the
// step; a base the health check passed skips the rerun; a log that names no
// test keeps the old flow; the health verdict says whether it was environment.
func TestFailureRouting(t *testing.T) {
	t.Parallel()
	for _, sc := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"environment class is infra and an issue", routingEnvironmentClassIsInfraAndAnIssue},
		{"a failure on the base too does not fail the step", routingAFailureOnTheBaseTooDoesNotFailTheStep},
		{"only the tests that pass on the base fail the step", routingOnlyTheTestsThatPassOnTheBaseFailTheStep},
		{"a step that is the repair is not excused", routingAStepThatIsTheRepairIsNotExcused},
		{"a healthy base skips the rerun", routingAHealthyBaseSkipsTheRerun},
		{"a log without test names keeps the old flow", routingALogWithoutTestNamesKeepsTheOldFlow},
		{"health verdict names the failing tests and is not environment", routingHealthVerdictNamesTheFailingTestsAndIsNotEnvironment},
	} {
		t.Run(sc.name, func(t *testing.T) {
			t.Parallel() // each scenario builds its own world in its own temp directory
			sc.run(t)
		})
	}
}

func routingEnvironmentClassIsInfraAndAnIssue(t *testing.T) {
	ctx := context.Background()
	w, fr := brokenBase(t)
	w.commit(map[string]string{"extra.go": "package sum\n"})
	r := w.req()
	r.Commands = [][]string{{"sh", "-c", "echo 'listen unix /tmp/x: bind: Operation not permitted'; exit 1"}}
	ev, err := Run(ctx, w.env, r)
	if err != nil || ev.Name != model.EventInfra || !strings.HasPrefix(ev.Detail, EnvDetailPrefix) {
		t.Fatalf("event %+v err %v, want an environment infra event", ev, err)
	}
	if len(fr.issues) != 1 || fr.issues[0].Step != "r1/S1" || fr.issues[0].Signature != "operation not permitted" ||
		!strings.Contains(strings.Join(fr.issues[0].Command, " "), "sh -c") || len(fr.main) != 0 {
		t.Errorf("issues %+v main %+v, want one issue of the step and no main failure", fr.issues, fr.main)
	}
	h, err := RunHealth(ctx, w.env, w.healthReq(w.fetchHead(), r.Commands[0]))
	if err != nil || h.OK || !h.Env {
		t.Fatalf("health %+v err %v, want an environment failure", h, err)
	}
}

func routingAFailureOnTheBaseTooDoesNotFailTheStep(t *testing.T) {
	ctx := context.Background()
	w, fr := brokenBase(t)
	w.commit(map[string]string{"extra.go": "package sum\n"})
	ev, err := Run(ctx, w.env, w.req())
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v err %v, want pass: TestSum fails on the base too", ev, err)
	}
	if len(fr.main) != 1 || fr.main[0].Step != "r1/S1" || len(fr.main[0].Failures) != 1 ||
		fr.main[0].Failures[0].Pkg != sumPkg || !slices.Equal(fr.main[0].Failures[0].Tests, []string{"TestSum"}) {
		t.Errorf("main failures %+v, want TestSum of %s once", fr.main, sumPkg)
	}
	if len(fr.issues) != 0 {
		t.Errorf("issues %+v, want none", fr.issues)
	}
}

func routingOnlyTheTestsThatPassOnTheBaseFailTheStep(t *testing.T) {
	ctx := context.Background()
	w, fr := brokenBase(t)
	w.commit(map[string]string{"new_test.go": "package sum\n\nimport \"testing\"\n\nfunc TestNew(t *testing.T) { t.Fatal(\"new\") }\n"})
	ev, err := Run(ctx, w.env, w.req())
	if err != nil || ev.Name != model.EventCheckFail || !slices.Equal(ev.FailingTests, []string{"TestNew"}) {
		t.Fatalf("event %+v err %v, want check_fail listing only TestNew", ev, err)
	}
	if !strings.Contains(ev.LogTail, "not caused by this change: TestSum") {
		t.Errorf("log tail %q does not say TestSum is on the base", ev.LogTail)
	}
	if len(fr.main) != 1 || !slices.Equal(fr.main[0].Failures[0].Tests, []string{"TestSum"}) {
		t.Errorf("main failures %+v, want TestSum only (TestNew passes nowhere on base: it does not exist there)", fr.main)
	}
}

func routingAStepThatIsTheRepairIsNotExcused(t *testing.T) {
	ctx := context.Background()
	w, fr := brokenBase(t)
	fr.noExcuse = true
	w.commit(map[string]string{"extra.go": "package sum\n"})
	ev, err := Run(ctx, w.env, w.req())
	if err != nil || ev.Name != model.EventCheckFail || !slices.Equal(ev.FailingTests, []string{"TestSum"}) {
		t.Fatalf("event %+v err %v, want check_fail for TestSum", ev, err)
	}
}

func routingAHealthyBaseSkipsTheRerun(t *testing.T) {
	ctx := context.Background()
	w, fr := brokenBase(t)
	fr.healthy = true
	w.commit(map[string]string{"extra.go": "package sum\n"})
	ev, err := Run(ctx, w.env, w.req())
	if err != nil || ev.Name != model.EventCheckFail || !slices.Equal(ev.FailingTests, []string{"TestSum"}) {
		t.Fatalf("event %+v err %v, want the old flow: check_fail for TestSum", ev, err)
	}
	if len(fr.asked) != 1 || len(fr.main) != 0 || w.baseRerunDirExists() {
		t.Errorf("asked %v, main %v, base checked out %v; want the health record asked and no rerun", fr.asked, fr.main, w.baseRerunDirExists())
	}
}

func routingALogWithoutTestNamesKeepsTheOldFlow(t *testing.T) {
	ctx := context.Background()
	w, fr := brokenBase(t)
	w.commit(map[string]string{"bad.go": "package sum\n\nfunc broken( {\n"})
	ev, err := Run(ctx, w.env, w.req())
	if err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("event %+v err %v, want check_fail", ev, err)
	}
	if len(fr.asked) != 0 || len(fr.main) != 0 || w.baseRerunDirExists() {
		t.Errorf("asked %v main %v: a build failure must not be compared with the base", fr.asked, fr.main)
	}
}

func routingHealthVerdictNamesTheFailingTestsAndIsNotEnvironment(t *testing.T) {
	ctx := context.Background()
	w, _ := brokenBase(t)
	w.commit(map[string]string{"extra.go": "package sum\n"})
	h, err := RunHealth(ctx, w.env, w.healthReq(w.fetchHead(), []string{"go", "test", AffectedPlaceholder}))
	if err != nil || h.OK || h.Env {
		t.Fatalf("health %+v err %v, want a plain failure", h, err)
	}
	if len(h.Failing) != 1 || h.Failing[0].Pkg != sumPkg || !slices.Equal(h.Failing[0].Tests, []string{"TestSum"}) {
		t.Errorf("failing %+v, want TestSum of %s", h.Failing, sumPkg)
	}
}

func TestParseGoFailures(t *testing.T) {
	t.Parallel()
	multi := "--- FAIL: TestB (0.00s)\n    --- FAIL: TestB/sub (0.00s)\n--- FAIL: TestA (0.00s)\nFAIL\nFAIL\tp/x\t0.01s\nok  \tp/y\t0.01s\n--- FAIL: TestC (0.00s)\nFAIL\tp/z\t0.02s\nFAIL\n"
	got := ParseGoFailures(multi)
	if len(got) != 2 || got[0].Pkg != "p/x" || !slices.Equal(got[0].Tests, []string{"TestA", "TestB"}) || got[1].Pkg != "p/z" || !slices.Equal(got[1].Tests, []string{"TestC"}) {
		t.Errorf("parsed %+v", got)
	}
	for name, out := range map[string]string{
		"build failure": "FAIL\tp/x [build failed]\n",
		"timeout":       "panic: test timed out after 1s\nFAIL\tp/x\t1.00s\n",
		"stray test":    "--- FAIL: TestA (0.00s)\n",
		"nothing":       "ok  \tp/x\t0.01s\n",
	} {
		if got := ParseGoFailures(out); got != nil {
			t.Errorf("%s: parsed %+v, want nil", name, got)
		}
	}
	if p := RunPattern([]string{"TestA", "TestB"}); p != "^(TestA|TestB)$" {
		t.Errorf("pattern %q", p)
	}
}
