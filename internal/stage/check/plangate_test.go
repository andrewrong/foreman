package check

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

func (w *world) planReq(cmd string) PlanRequest {
	r := w.req()
	return PlanRequest{RunID: r.RunID, StepID: "r1/P1", SessionRepo: r.SessionRepo, SessionBranch: r.SessionBranch, RunDir: r.RunDir,
		Acceptance: []AcceptanceItem{{ID: "A1", Command: cmd}}}
}

const sumCmd = "go test -run TestSum ./..."

// test:plan-gate-accepts-red-tests (D-247): tests that fail on the assertion, or
// that cannot compile because the behaviour is not there yet, are a red plan;
// the head the coder starts from is the author's.
func TestPlanGateAcceptsRedTests(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		seed map[string]string
		want string
	}{
		"assertion fails":   {map[string]string{"sum.go": sumGo("a - b")}, "assertion"},
		"symbol is missing": {nil, "undefined"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorldSeeded(t, nil, tc.seed)
			w.commit(map[string]string{"sum_test.go": sumTest})
			ev, err := PlanGate(context.Background(), w.env, w.planReq(sumCmd))
			if err != nil || ev.Name != model.EventCheckPass || ev.Head == "" {
				t.Fatalf("%s: event %+v, %v; want check_pass with the head", tc.want, ev, err)
			}
		})
	}
}

// test:plan-gate-rejects-passing-tests (D-247): a test that already passes proves
// nothing; the verdict names the item and carries the command's output as it is.
func TestPlanGateRejectsPassingTests(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, map[string]string{"sum.go": sumGo("a + b")})
	w.commit(map[string]string{"sum_test.go": sumTest})
	ev, err := PlanGate(context.Background(), w.env, w.planReq(sumCmd))
	if err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("event %+v, %v; want check_fail", ev, err)
	}
	if !strings.Contains(ev.Detail, "A1") || !strings.Contains(ev.Detail, "already pass") {
		t.Errorf("detail %q does not say that A1 passes already", ev.Detail)
	}
	if !strings.Contains(ev.LogTail, "[acceptance exit 0]") {
		t.Errorf("log tail lacks the command's output:\n%s", ev.LogTail)
	}
}

// test:plan-gate-only-test-files (D-247): the author may change only tests; the
// verdict lists the other files and no test is run.
func TestPlanGateOnlyTestFiles(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": sumTest, "notes.md": "x\n"})
	ev, err := PlanGate(context.Background(), w.env, w.planReq(sumCmd))
	if err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("event %+v, %v; want check_fail", ev, err)
	}
	for _, want := range []string{"sum.go", "notes.md", "only test files"} {
		if !strings.Contains(ev.Detail, want) {
			t.Errorf("detail %q lacks %q", ev.Detail, want)
		}
	}
	if strings.Contains(ev.Detail, "sum_test.go") || strings.Contains(ev.LogTail, "[acceptance exit") {
		t.Errorf("a test file was listed or a test was run:\n%s\n%s", ev.Detail, ev.LogTail)
	}
}

// test:plan-gate-wrong-reason (D-247): a command that fails without naming a test
// or a missing symbol (a syntax error, a crashing script) is not red for the
// right reason; the log goes back verbatim.
func TestPlanGateWrongReason(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum_test.go": "package sum\n\nfunc (\n"})
	ev, err := PlanGate(context.Background(), w.env, w.planReq(sumCmd))
	if err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("event %+v, %v; want check_fail", ev, err)
	}
	if !strings.Contains(ev.Detail, "A1") || !strings.Contains(ev.Detail, "right reason") || !strings.Contains(ev.LogTail, "sum_test.go:3") {
		t.Errorf("detail %q, log:\n%s", ev.Detail, ev.LogTail)
	}
	w2 := newWorld(t)
	w2.commit(map[string]string{"sum_test.go": sumTest})
	ev, err = PlanGate(context.Background(), w2.env, w2.planReq("echo boom; exit 3"))
	if err != nil || ev.Name != model.EventCheckFail || !strings.Contains(ev.LogTail, "boom") || !strings.Contains(ev.LogTail, "[acceptance exit 3]") {
		t.Errorf("a failing script: event %+v, %v", ev, err)
	}
}

func TestPlanGateIsTestFile(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]bool{
		"a_test.go": true, "pkg/x/a_test.go": true, "test_a.py": true, "a_test.py": true, "web/a.test.ts": true,
		"web/a.spec.js": true, "tests/helper.py": true, "pkg/testdata/golden.txt": true, "src/__tests__/a.js": true,
		"sum.go": false, "notes.md": false, "testing.go": false, "go.mod": false, "contest/a.go": false,
	} {
		if got := IsTestFile(path); got != want {
			t.Errorf("IsTestFile(%q) = %v, want %v", path, got, want)
		}
	}
}

// test:plan-gate-falls-back-to-l0 (D-247): a requirement whose acceptance has no
// command (verify=test describes a behaviour) is red-checked by the project's L0
// commands: the test-only head must fail them; passing L0 proves nothing.
func TestPlanGateFallsBackToL0(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, map[string]string{"sum.go": sumGo("a - b")})
	w.commit(map[string]string{"sum_test.go": sumTest})
	r := w.planReq("")
	r.Commands = [][]string{{"go", "test", "./..."}}
	ev, err := PlanGate(context.Background(), w.env, r)
	if err != nil || ev.Name != model.EventCheckPass || !strings.Contains(ev.Note, "L0") {
		t.Fatalf("red L0: event %+v, %v; want check_pass noting L0", ev, err)
	}
	w2 := newWorldSeeded(t, nil, map[string]string{"sum.go": sumGo("a + b")})
	w2.commit(map[string]string{"sum_test.go": sumTest})
	r2 := w2.planReq("")
	r2.Commands = [][]string{{"go", "test", "./..."}}
	ev, err = PlanGate(context.Background(), w2.env, r2)
	if err != nil || ev.Name != model.EventCheckFail || !strings.Contains(ev.Detail, "L0") || !strings.Contains(ev.Detail, "already passes") {
		t.Errorf("green L0: event %+v, %v; want check_fail naming L0", ev, err)
	}
}
