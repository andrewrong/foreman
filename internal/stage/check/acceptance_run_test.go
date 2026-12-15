package check

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:acceptance-run-names-must-run (D-272): an acceptance command that is
// `go test -run <names>` passes only when every name actually ran; a pattern
// that matches no test (go prints "no tests to run" and exits 0) fails the item
// and the failure text names the missing tests.
func TestAcceptanceRunNamesMustRun(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": sumTest})
	run := func(cmd string) model.Event {
		t.Helper()
		r := w.req()
		r.Acceptance = []AcceptanceItem{{ID: "A1", Command: cmd}}
		ev, err := Run(ctx, w.env, r)
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	cases := []struct {
		name, cmd string
		missing   []string // nil: the item passes
	}{
		{"names exist", "go test ./... -run TestSum", nil},
		{"missing name", "go test ./... -run TestSumMissing", []string{"TestSumMissing"}},
		{"alternation names only the absent", "go test ./... -run 'TestSum|TestGhost|^TestPhantom$'", []string{"TestGhost", "TestPhantom"}},
		{"after other commands", "test -f sum.go && go test -count=1 -run=TestGhost ./...", []string{"TestGhost"}},
	}
	for _, c := range cases {
		ev := run(c.cmd)
		if c.missing == nil {
			if ev.Name != model.EventCheckPass {
				t.Errorf("%s: %+v, want check_pass", c.name, ev)
			}
			continue
		}
		if ev.Name != model.EventCheckFail || len(ev.FailingTests) != 1 || ev.FailingTests[0] != "acceptance-A1" {
			t.Errorf("%s: %+v, want check_fail acceptance-A1", c.name, ev)
			continue
		}
		want := "no test matches -run " + strings.Join(c.missing, ", ") + "; name your test " + strings.Join(c.missing, ", ") + " "
		if !strings.Contains(ev.LogTail, want) {
			t.Errorf("%s: tail lacks %q:\n%s", c.name, want, ev.LogTail)
		}
	}
}

// test:acceptance-pytest-selector-finding (D-302): pytest exits 5 when -k
// selects nothing; the failure text then says no test matches the -k
// expression and names the test to write, instead of a bare exit code.
func TestAcceptancePytestSelectorFinding(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": sumTest})
	r := w.req()
	r.Acceptance = []AcceptanceItem{{ID: "A1", Command: "pytest() { exit 5; }; pytest tests -k test_ghost"}}
	ev, err := Run(context.Background(), w.env, r)
	if err != nil {
		t.Fatal(err)
	}
	want := "no test matches -k test_ghost; name your test test_ghost "
	if ev.Name != model.EventCheckFail || len(ev.FailingTests) != 1 || ev.FailingTests[0] != "acceptance-A1" || !strings.Contains(ev.LogTail, want) {
		t.Errorf("%+v, want check_fail acceptance-A1 with %q", ev, want)
	}
	cmd := "pytest tests -k test_ghost"
	if got := pytestNoMatch(cmd, "[acceptance exit 1]"); got != "" {
		t.Errorf("a plain pytest failure (exit 1) was reported as an unmatched selector: %q", got)
	}
	if got := pytestNoMatch("go test ./...", "[acceptance exit 5]"); got != "" {
		t.Errorf("a non-pytest command got a pytest finding: %q", got)
	}
}

// test:acceptance-run-sees-piped-go-test (D-453): the incident command
// `go test -run X -v | grep -q -- '--- PASS: X'` hands go's output to grep, so
// the check stage never saw the "=== RUN" lines and called the existing,
// passing test missing. A named test that ran through a pipe counts as run; a
// name that ran nowhere still fails the item when the output is piped.
func TestAcceptanceRunSeesPipedGoTest(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": sumTest})
	run := func(cmd string) model.Event {
		t.Helper()
		r := w.req()
		r.Acceptance = []AcceptanceItem{{ID: "A1", Command: cmd}}
		ev, err := Run(ctx, w.env, r)
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	if ev := run("go test ./... -run 'TestSum' -v | grep -q -- '--- PASS: TestSum'"); ev.Name != model.EventCheckPass {
		t.Errorf("piped go test of an existing test: %+v, want check_pass", ev)
	}
	if ev := run("go test ./... -run TestSum | cat"); ev.Name != model.EventCheckPass {
		t.Errorf("piped go test without -v: %+v, want check_pass", ev)
	}
	ev := run("go test ./... -run TestGhost -v | cat")
	if ev.Name != model.EventCheckFail || !strings.Contains(ev.LogTail, "no test matches -run TestGhost; name your test TestGhost ") {
		t.Errorf("piped go test of a missing test: %+v, want check_fail naming TestGhost", ev)
	}
	// go's own failure still decides when its output is piped to something else.
	if ev := run("go test ./... -run TestSum -v | cat; go test ./nonexistent/..."); ev.Name != model.EventCheckFail {
		t.Errorf("a failing go test after a piped one: %+v, want check_fail", ev)
	}
}

// test:acceptance-vacuous-selector-is-mechanical (D-454 4): a finding that
// carries the exact instruction (name your test X) marks the event mechanical,
// so a repeat of it is not an early hand-off; an ordinary failure is not.
func TestAcceptanceVacuousSelectorIsMechanical(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": sumTest})
	run := func(cmd string) model.Event {
		t.Helper()
		r := w.req()
		r.Acceptance = []AcceptanceItem{{ID: "A1", Command: cmd}}
		ev, err := Run(context.Background(), w.env, r)
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	for name, cmd := range map[string]string{
		"vacuous go -run": "go test ./... -run TestGhost",
		"pytest exit 5":   "pytest() { exit 5; }; pytest tests -k test_ghost",
	} {
		if ev := run(cmd); ev.Name != model.EventCheckFail || !ev.Mechanical {
			t.Errorf("%s: %+v, want a mechanical check_fail", name, ev)
		}
	}
	if ev := run("false"); ev.Name != model.EventCheckFail || ev.Mechanical {
		t.Errorf("a plain failure: %+v, want check_fail that is not mechanical", ev)
	}
}
