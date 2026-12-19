package context

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/forge/ops"
)

const tailChecks = `{"check_runs":[{"id":7,"name":"ci.yml#web","status":"completed","conclusion":"failure","head_sha":"s1","check_suite":{"id":1}}]}`

// tailReport runs the failing job's log through the base-failure report, the
// path that turns a CI job log into the finding's log tail.
func tailReport(t *testing.T, log string) string {
	t.Helper()
	o := baseRedOps(t, tailChecks, map[int64]string{7: log})
	red := ops.BaseRed{SHA: "s1", Runs: []ops.Run{{ID: 12, Name: "ci", Conclusion: "failure", HeadSHA: "s1"}}}
	return BaseFailureReport(context.Background(), o, ops.Repo{Owner: "acme", Name: "widgets"}, ops.Call{}, red).LogTail
}

func stamped(lines ...string) string {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString("2026-12-18T10:00:00.1234567Z " + l + "\n")
	}
	return b.String()
}

// webLog is a bun test log shaped like the real failure: many passing lines,
// several naming SecurityError, one failing test, the error, the exit code,
// then the post-job cleanup.
func webLog() string {
	lines := []string{"##[group]Run bun test", "bun test v1.2.0"}
	for i := 0; i < 36; i++ {
		l := fmt.Sprintf("(pass) camera case %d [0.%02dms]", i, i)
		if i%3 == 0 {
			l = fmt.Sprintf("(pass) camera failure SecurityError is shown %d [0.%02dms]", i, i)
		}
		lines = append(lines, l)
	}
	lines = append(lines, "(fail) mounts the app [1.20ms]", "error: missing #app", " 36 pass", " 1 fail",
		"##[error]Process completed with exit code 1.", "Post job cleanup.")
	for i := 0; i < 12; i++ {
		lines = append(lines, fmt.Sprintf("[command]/usr/bin/git config --local --get-all core.setting%d", i))
	}
	return stamped(lines...)
}

// D-539: a passing line never goes into the finding (bun prints "SecurityError"
// in passing test names), the failure does, and the cleanup after the failing
// step does not push it out or take its place.
func TestCiLogKeepsFailureNotPassLines(t *testing.T) {
	t.Parallel()
	got := tailReport(t, webLog())
	for _, want := range []string{"== ci.yml#web", "(fail) mounts the app", "error: missing #app", "exit code 1"} {
		if !strings.Contains(got, want) {
			t.Errorf("log tail lacks %q:\n%s", want, got)
		}
	}
	for _, bad := range []string{"(pass)", "SecurityError", "Post job cleanup", "git config"} {
		if strings.Contains(got, bad) {
			t.Errorf("log tail keeps %q:\n%s", bad, got)
		}
	}
}

// test:ci-log-runner-families (D-539): each runner's failure lines reach the
// finding and its passing lines do not.
func TestCiLogRunnerFamilies(t *testing.T) {
	t.Parallel()
	cases := map[string]struct{ pass, fail string }{
		"go":     {"--- PASS: TestOne (0.00s)\nok  \texample.test/one\t0.01s", "--- FAIL: TestTwo (0.00s)\n    two_test.go:9: got 1 want 2\nFAIL\texample.test/two"},
		"vitest": {" ✓ src/a.test.ts (2 tests) 5ms", " ✗ src/b.test.ts > totals\n FAIL  src/b.test.ts > totals"},
		"pytest": {"tests/test_a.py::test_one PASSED  [ 50%]", "FAILED tests/test_b.py::test_two - assert 1 == 2\nE   assert 1 == 2"},
		"tsc":    {"✔ built", "src/cart.ts:12:5: error TS2304: Cannot find name 'x'."},
	}
	for name, c := range cases {
		var lines []string
		for i := 0; i < 15; i++ {
			lines = append(lines, "setup noise line "+fmt.Sprint(i))
		}
		lines = append(lines, strings.Split(c.pass, "\n")...)
		lines = append(lines, strings.Split(c.fail, "\n")...)
		lines = append(lines, "##[error]Process completed with exit code 1.", "Post job cleanup.", "[command]/usr/bin/git config --local --name-only")
		got := tailReport(t, stamped(lines...))
		for _, l := range strings.Split(c.fail, "\n") {
			if !strings.Contains(got, l) {
				t.Errorf("%s: log tail lacks %q:\n%s", name, l, got)
			}
		}
		for _, l := range strings.Split(c.pass, "\n") {
			if strings.Contains(got, l) {
				t.Errorf("%s: log tail keeps the passing line %q:\n%s", name, l, got)
			}
		}
		if strings.Contains(got, "git config") {
			t.Errorf("%s: log tail keeps the cleanup:\n%s", name, got)
		}
	}
}

// With no recognizable failure line the tail of the failing step is kept, not
// the post-job cleanup after it (D-539 4).
func TestCiLogFallsBackToStepTail(t *testing.T) {
	t.Parallel()
	var lines []string
	for i := 0; i < 120; i++ {
		lines = append(lines, fmt.Sprintf("step output %d", i))
	}
	lines = append(lines, "the step stopped without a word", "Post job cleanup.", "[command]/usr/bin/git config --local --name-only", "Cleaning up orphan processes")
	got := tailReport(t, stamped(lines...))
	if !strings.Contains(got, "the step stopped without a word") || !strings.Contains(got, "step output 119") {
		t.Errorf("log tail lost the end of the failing step:\n%s", got)
	}
	for _, bad := range []string{"Post job cleanup", "git config", "Cleaning up"} {
		if strings.Contains(got, bad) {
			t.Errorf("log tail keeps %q:\n%s", bad, got)
		}
	}
}
