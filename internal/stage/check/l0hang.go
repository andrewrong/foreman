package check

import "regexp"

// D-579: an L0 command killed at l0_budget.timeout is the change's failure
// when its own output shows the project's tests failed, were cancelled or
// timed out: a test that hangs keeps the runner (or its open handles) alive
// until the limit, and the coder must be told which test, as for any failing
// test. Output without such a line (a silent hang, a hang while installing)
// stays infra (D-195).
var testFailureEvidence = regexp.MustCompile(`(?m)` +
	`^✖ failing tests:` + // node:test summary
	`|^ℹ (?:fail|cancelled) [1-9]` + // node:test counters
	`|\btest timed out after \d+ms` + // node:test per-test timeout
	`|^panic: test timed out after` + // go test -timeout
	`|^\s*--- FAIL: ` + // go test
	`|^Tests:\s.*\b[1-9]\d* failed` + // jest, vitest
	`|^=+ .*\b[1-9]\d* failed`) // pytest

// showsTestFailure reports whether the output of a command shows a failed,
// cancelled or timed-out test of the project itself.
func showsTestFailure(own string) bool { return testFailureEvidence.MatchString(own) }
