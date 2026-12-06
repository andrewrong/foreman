package check

import "regexp"

var (
	// pytestFailed is a short-summary line of a test that failed in its body.
	pytestFailed = regexp.MustCompile(`(?m)^FAILED \S+::\S+`)
	// pytestSymbol is a missing-symbol error: a collection error line of the short
	// summary, or the E line of a traceback, or a FAILED line's reason.
	pytestSymbol = regexp.MustCompile(`(?m)^(?:ERROR \S+ - |FAILED \S+ - |E\s+)(?:ImportError|ModuleNotFoundError|AttributeError|NameError)\b`)
	// pytestNoPytest is pytest itself missing from the environment, not a symbol.
	pytestNoPytest = regexp.MustCompile(`No module named '?"?pytest\b`)
	// pytestBroken are the signs of a test file that cannot be read, or of a
	// toolchain that did not run: syntax errors, uv's own errors, a missing command.
	pytestBroken = regexp.MustCompile(`(?m)(?:^(?:ERROR \S+ - |FAILED \S+ - |E\s+)(?:SyntaxError|IndentationError|TabError)\b|^error: |command not found)`)
)

// pytestRed says whether a pytest log is red for the right reason (D-285): a
// test that failed by name, or a collection error or failure that names a symbol
// the production code lacks. A syntax error, a toolchain failure, a fixture error
// and an empty collection are not: they name no test and no missing symbol.
func pytestRed(log string) bool {
	if pytestBroken.MatchString(log) || pytestNoPytest.MatchString(log) {
		return false
	}
	return pytestFailed.MatchString(log) || pytestSymbol.MatchString(log)
}
