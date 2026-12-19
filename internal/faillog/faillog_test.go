package faillog

import (
	"strings"
	"testing"
)

// passLines are lines that report a passing test in the common runners.
func passLines() map[string][]string {
	return map[string][]string{
		"bun":    {"(pass) camera failure SecurityError is shown [0.31ms]", "  (pass) Error boundary renders"},
		"go":     {"--- PASS: TestErrorWrap (0.00s)", "    --- PASS: TestErrorWrap/sub (0.00s)", "ok  \tgithub.com/acme/app/internal/errs\t0.012s"},
		"vitest": {" ✓ src/error.test.ts (3 tests) 12ms", "   ✔ handles Error objects", " ✓ shows the error banner"},
		"pytest": {"tests/test_err.py::test_error_path PASSED                  [ 12%]", "tests/test_err.py::test_error_path PASSED"},
	}
}

// failLines are lines that report a failure in the common runners.
func failLines() map[string][]string {
	return map[string][]string{
		"bun":      {"(fail) mounts the app [1.20ms]", "error: missing #app", "  error: expect(received).toBe(expected)", " 1 fail"},
		"go":       {"--- FAIL: TestCart (0.00s)", "FAIL\tgithub.com/acme/app/cart\t0.004s", "FAIL github.com/acme/app", "panic: runtime error: index out of range", "    cart_test.go:42: got 2 want 3"},
		"pytest":   {"FAILED tests/test_cart.py::test_total - assert 2 == 3", "E   assert 2 == 3", "tests/test_cart.py::test_total FAILED  [ 50%]", "=================== FAILURES ==================="},
		"vitest":   {" ✗ src/cart.test.ts > totals", " ✘ totals", " × totals the cart 3ms", " ✕ totals the cart", " FAIL  src/cart.test.ts > totals", " ● Cart › totals"},
		"compiler": {"src/cart.ts:12:5: error TS2304: Cannot find name 'x'.", "./main.go:9:2: undefined: foo", "cart.rs:4:1: error[E0425]: cannot find value `y`"},
		"actions":  {"##[error]Process completed with exit code 1."},
	}
}

func TestFailLogPassLinesNeverFail(t *testing.T) {
	t.Parallel()
	for runner, lines := range passLines() {
		for _, l := range lines {
			if !IsPass(l) || IsFailure(l) {
				t.Errorf("%s: %q: IsPass=%v IsFailure=%v, want a pass line that is no failure", runner, l, IsPass(l), IsFailure(l))
			}
		}
	}
}

func TestFailLogFailureLinesCount(t *testing.T) {
	t.Parallel()
	for runner, lines := range failLines() {
		for _, l := range lines {
			if IsPass(l) || !IsFailure(l) {
				t.Errorf("%s: %q: IsPass=%v IsFailure=%v, want a failure line", runner, l, IsPass(l), IsFailure(l))
			}
		}
	}
}

// A real error line that merely contains the word pass is still a failure.
func TestFailLogErrorWithPassWordStays(t *testing.T) {
	t.Parallel()
	for _, l := range []string{
		"error: password check failed",
		"--- FAIL: TestPassthrough (0.00s)",
		"(fail) passes the token through [0.5ms]",
		"FAILED tests/test_auth.py::test_pass_through - KeyError",
		"auth.go:7:3: pass declared and not used",
		"##[error]bypass failed",
		"Error: could not pass the gate",
	} {
		if IsPass(l) || !IsFailure(l) {
			t.Errorf("%q: IsPass=%v IsFailure=%v, want a failure line", l, IsPass(l), IsFailure(l))
		}
	}
}

func TestFailLogPlainLinesAreNeither(t *testing.T) {
	t.Parallel()
	for _, l := range []string{"Post job cleanup.", "[command]/usr/bin/git config --local --name-only --get-regexp core.sshCommand", "bun test v1.2.0", "Run bun test"} {
		if IsPass(l) || IsFailure(l) {
			t.Errorf("%q should be neither pass nor failure", l)
		}
	}
}

func numbered(prefix string, n int) []string {
	var out []string
	for i := 0; i < n; i++ {
		out = append(out, prefix+strings.Repeat("x", 40)+" "+string(rune('a'+i%26)))
	}
	return out
}

// A log that fits is returned as it is; a short non-log reason too.
func TestFailLogCutLeavesShortTextAlone(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"spec conflict: A1 contradicts A2", "== ci.yml#web\nerror: missing #app", "- [high] a.go:1 problem\n- [low] b.go:2 other"} {
		if got := Cut(s, 1500, 0); got != s {
			t.Errorf("Cut(%q) = %q, want it unchanged", s, got)
		}
	}
}

// A long log keeps its header and the failing part, drops what follows, and
// says it cut (D-539).
func TestFailLogCutKeepsHeaderAndFailure(t *testing.T) {
	t.Parallel()
	pre := strings.Join(numbered("setup ", 40), "\n")
	post := strings.Join(numbered("cleanup ", 40), "\n")
	log := "== ci.yml#web\n" + pre + "\n(fail) mounts the app [1.20ms]\nerror: missing #app\n##[error]Process completed with exit code 1.\n" + post
	got := Cut(log, 600, 0)
	for _, want := range []string{"== ci.yml#web", "(fail) mounts the app", "error: missing #app", "exit code 1", CutNote} {
		if !strings.Contains(got, want) {
			t.Errorf("cut lacks %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "cleanup ") >= 40 || strings.Count(got, "setup ") > 1 {
		t.Errorf("cut keeps text around the failure that should have gone:\n%s", got)
	}
	if n := len([]rune(got)); n > 600 {
		t.Errorf("cut is %d runes, want <= 600", n)
	}
}

// With no recognizable failure line the tail stays (D-265), under the header.
func TestFailLogCutFallsBackToTail(t *testing.T) {
	t.Parallel()
	log := "== lint\n" + strings.Join(numbered("line ", 60), "\n") + "\nthe very last line"
	got := Cut(log, 400, 0)
	if !strings.HasPrefix(got, "== lint\n") || !strings.Contains(got, "the very last line") || !strings.Contains(got, CutNote) {
		t.Errorf("fallback cut lost header, tail or note:\n%s", got)
	}
	if strings.Contains(got, "line "+strings.Repeat("x", 40)+" a\n") {
		t.Errorf("fallback cut kept the head:\n%s", got)
	}
}

// A list of findings is not a log: a long one keeps its head.
func TestFailLogCutKeepsHeadOfFindingList(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for i := 0; i < 30; i++ {
		b.WriteString("- [high] a.go:1 Error handling is missing in case " + strings.Repeat("y", 30) + "\n")
	}
	got := Cut(b.String(), 300, 0)
	if !strings.HasPrefix(got, "- [high] a.go:1") || !strings.HasSuffix(got, CutNote) {
		t.Errorf("finding list cut wrongly:\n%s", got)
	}
}

// The line limit holds the failing part too (the issue line keeps 6 lines).
func TestFailLogCutByLines(t *testing.T) {
	t.Parallel()
	log := "== ci.yml#web\n" + strings.Join(numbered("setup ", 20), "\n") + "\nerror: missing #app\n" + strings.Join(numbered("cleanup ", 20), "\n")
	got := Cut(log, 100000, 6)
	if n := strings.Count(got, "\n") + 1; n > 6 {
		t.Errorf("%d lines, want <= 6:\n%s", n, got)
	}
	if !strings.Contains(got, "error: missing #app") || !strings.HasPrefix(got, "== ci.yml#web") {
		t.Errorf("line cut lost the header or the failure:\n%s", got)
	}
}

// The header may sit below an intro line (an ask text): it stays, the intro
// goes when the failing part needs the room.
func TestFailLogCutKeepsHeaderBelowIntro(t *testing.T) {
	t.Parallel()
	log := "intro line\n== ci.yml#web\n" + strings.Join(numbered("setup ", 20), "\n") + "\n(fail) mounts the app\nerror: missing #app\n" + strings.Join(numbered("cleanup ", 20), "\n")
	got := Cut(log, 100000, 6)
	if !strings.HasPrefix(got, "== ci.yml#web\n") || !strings.Contains(got, "error: missing #app") || strings.Contains(got, "intro line") {
		t.Errorf("cut lost the header or the failure:\n%s", got)
	}
}

// Reason is one line: a plain reason gives its first line, a log its header
// and failing part with the cut said.
func TestFailLogReasonIsOneLine(t *testing.T) {
	t.Parallel()
	if got := Reason("spec conflict: A1\nsecond line", 240); got != "spec conflict: A1" {
		t.Errorf("plain reason = %q", got)
	}
	log := "== ci.yml#web\n" + strings.Join(numbered("setup ", 30), "\n") + "\n(fail) mounts the app\nerror: missing #app\n" + strings.Join(numbered("cleanup ", 30), "\n")
	got := Reason(log, 240)
	if strings.Contains(got, "\n") || !strings.HasPrefix(got, "== ci.yml#web | ") || !strings.Contains(got, "error: missing #app") || !strings.HasSuffix(got, CutNote) {
		t.Errorf("log reason = %q", got)
	}
}
