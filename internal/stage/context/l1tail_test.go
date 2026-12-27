package context

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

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

// goDump is a real "go test" failure with one multi-line t.Log, in GitHub job
// log format (testdata/ci_go_dump.txt).
func goDump(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/ci_go_dump.txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// blockLines is the output of one failing test: its header and n message lines.
func blockLines(name string, n int) []string {
	out := []string{"--- FAIL: " + name + " (60.00s)", "    x_test.go:9: captured log of " + name + ":"}
	for i := 1; i < n; i++ {
		out = append(out, fmt.Sprintf("        %s line %d", name, i))
	}
	return out
}

// omitted checks that got says exactly how many lines of want it left out.
func omitted(t *testing.T, got string, want []string) {
	t.Helper()
	missing := 0
	have := map[string]bool{}
	for _, l := range strings.Split(got, "\n") {
		have[l] = true
	}
	for _, l := range want {
		if !have[l] {
			missing++
		}
	}
	said := 0
	for _, m := range omittedRE.FindAllStringSubmatch(got, -1) {
		n, _ := strconv.Atoi(m[1])
		said += n
	}
	if missing == 0 || said != missing {
		t.Errorf("%d lines missing, the markers say %d:\n%s", missing, said, got)
	}
}

var omittedRE = regexp.MustCompile(`\[\.\.\. (\d+) lines omitted \.\.\.\]`)

func withinLimits(t *testing.T, got string) {
	t.Helper()
	if n := strings.Count(got, "\n") + 1; n > 80 || len(got) > 8000 {
		t.Errorf("%d lines, %d bytes: over 80 lines or 8000 bytes:\n%s", n, len(got), got)
	}
}

// D-645: the output indented under a Go "--- FAIL" line is the test's own and
// stays whole, pass-like lines included; it ends where the indentation falls
// back, after which the 1-before/3-after rule applies again.
func TestCiLogGoDumpKeepsBlock(t *testing.T) {
	t.Parallel()
	got := tailReport(t, goDump(t))
	for _, want := range []string{"--- FAIL: TestReconnectResumesSchedule", "captured service log:",
		"ok  bus handshake reply", "\n        PASS\n", "✓ health probe answered", "n=1 backoff", "n=40 backoff",
		"sched/bus.go:88", "created by example.test/sched.(*Scheduler).Start", "deadlock: onReconnect holds s.mu", "exit code 1"} {
		if !strings.Contains(got, want) {
			t.Errorf("log tail lacks %q:\n%s", want, got)
		}
	}
	if omittedRE.MatchString(got) || strings.Contains(got, "git config") || strings.Contains(got, "shell:") {
		t.Errorf("log tail is cut or keeps noise:\n%s", got)
	}
	withinLimits(t, got)

	var far []string
	for i := 0; i < 8; i++ {
		far = append(far, fmt.Sprintf("after the block %d", i))
	}
	token := "ghp_" + "R7kQ2mX9vL4tP8wZ" + "3bN6cD1fG5hJ0sA2yU9a"
	lines := append([]string{"--- FAIL: TestKey (0.00s)", "    key_test.go:3: env:", "        TOKEN=" + token, "        --- PASS: printed by the test"}, far...)
	got = tailReport(t, stamped(lines...))
	if !strings.Contains(got, "printed by the test") || strings.Contains(got, "after the block 5") {
		t.Errorf("block does not end where the indentation falls back:\n%s", got)
	}
	if strings.Contains(got, token) || !strings.Contains(got, "[redacted:") {
		t.Errorf("block is not redacted:\n%s", got)
	}
}

// D-645: an over-long block is cut from its middle, the header, the first
// message lines and the end stay, and one marker says how many lines went.
func TestCiLogLongDumpCutsMiddle(t *testing.T) {
	t.Parallel()
	block := blockLines("TestHang", 300)
	got := tailReport(t, stamped(append(block, "FAIL", "##[error]Process completed with exit code 1.")...))
	for _, want := range []string{block[0], block[1], block[2], block[3], block[len(block)-1], "exit code 1"} {
		if !strings.Contains(got, want) {
			t.Errorf("log tail lacks %q:\n%s", want, got)
		}
	}
	if n := len(omittedRE.FindAllString(got, -1)); n != 1 {
		t.Errorf("%d markers, want 1:\n%s", n, got)
	}
	omitted(t, got, block)
	withinLimits(t, got)
}

// D-645: every failing test keeps its header and first message lines, also
// when a short block stands between long ones and across several jobs.
func TestCiLogSeveralFailuresKeepHeaders(t *testing.T) {
	t.Parallel()
	a, b, c := blockLines("TestOne", 200), blockLines("TestTwo", 4), blockLines("TestThree", 200)
	sub := []string{"--- FAIL: TestTable (0.00s)", "    --- FAIL: TestTable/empty (0.00s)", "        t_test.go:4: got 1"}
	all := append(append(append(append([]string{}, a...), b...), sub...), c...)
	log := cleanLog(stamped(all...))
	jobs := []ops.CheckRun{{ID: 1, Name: "linux"}, {ID: 2, Name: "macos"}}
	for _, n := range []int{1, 2} {
		got := logTail(jobs[:n], map[int64]string{1: log, 2: log})
		for _, want := range []string{a[0], a[1], b[0], b[len(b)-1], c[0], c[1], sub[0], sub[1], sub[2]} {
			if strings.Count(got+"\n", want+"\n") < n {
				t.Errorf("%d jobs: log tail lacks %q:\n%s", n, want, got)
			}
		}
		if n == 1 {
			omitted(t, got, all)
		}
		withinLimits(t, got)
	}
}

// D-645: the byte limit cuts the same way, and one huge line is clipped
// instead of taking the whole excerpt or vanishing.
func TestCiLogByteLimitKeepsHeader(t *testing.T) {
	t.Parallel()
	block := []string{"--- FAIL: TestWide (0.00s)", "    w_test.go:9: state:"}
	for i := 0; i < 50; i++ {
		block = append(block, fmt.Sprintf("        row %d %s", i, strings.Repeat("é", 200)))
	}
	got := tailReport(t, stamped(block...))
	for _, want := range []string{block[0], block[1], block[2], block[len(block)-1]} {
		if !strings.Contains(got, want) {
			t.Errorf("log tail lacks %q:\n%s", want, got)
		}
	}
	omitted(t, got, block)
	withinLimits(t, got)

	huge := "        HUGE " + strings.Repeat("é", 20000)
	got = tailReport(t, stamped("--- FAIL: TestHuge (0.00s)", huge, "        the last word"))
	for _, want := range []string{"--- FAIL: TestHuge", "HUGE éé", "the last word"} {
		if !strings.Contains(got, want) {
			t.Errorf("log tail lacks %q:\n%.300s", want, got)
		}
	}
	if !utf8.ValidString(got) {
		t.Error("log tail cuts inside a rune")
	}
	withinLimits(t, got)
}

// D-653: a failed step that names its reason in no recognised way keeps the end
// of its own output, from after its header group, within the limits.
func TestCiLogStepOutputBounded(t *testing.T) {
	t.Parallel()
	step := func(name string, out ...string) []string {
		return append([]string{"##[group]Run " + name, "shell: bash", "##[endgroup]"}, out...)
	}
	var out []string
	for i := 0; i < 200; i++ {
		out = append(out, fmt.Sprintf("budget: entry %d", i))
	}
	lines := append(step("./build", "built the thing"), step("./budget", append(out, "--- PASS: printed by the script", "exit status 1",
		"##[error]Process completed with exit code 1.")...)...)
	got := tailReport(t, stamped(lines...))
	for _, want := range []string{"budget: entry 199", "budget: entry 130", "exit status 1", "exit code 1"} {
		if !strings.Contains(got, want) {
			t.Errorf("log tail lacks %q:\n%s", want, got)
		}
	}
	for _, bad := range []string{"built the thing", "shell:", "--- PASS"} {
		if strings.Contains(got, bad) {
			t.Errorf("log tail keeps %q:\n%s", bad, got)
		}
	}
	withinLimits(t, got)

	// A step with a recognised failure line keeps only the lines around it.
	got = tailReport(t, stamped(step("./vet", "vet noise", "more noise", "src/a.go:3:1: broken", "a", "b", "c", "d",
		"##[error]Process completed with exit code 2.")...))
	if !strings.Contains(got, "src/a.go:3:1: broken") || strings.Contains(got, "vet noise") {
		t.Errorf("a step with a failure line must keep its excerpt:\n%s", got)
	}

	// Failed steps share the limits: a later long one does not push out the
	// reason of an earlier one, recognised or not.
	exit := "##[error]Process completed with exit code 1."
	for name, reason := range map[string]string{"recognised": "src/a.go:3:1: broken", "plain": "lint: a.txt has no newline"} {
		got = tailReport(t, stamped(append(step("./first", reason, exit), step("./budget", append(out, exit)...)...)...))
		for _, want := range []string{reason, "budget: entry 199", "budget: entry 130"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s first step: log tail lacks %q:\n%s", name, want, got)
			}
		}
		withinLimits(t, got)
	}
}
