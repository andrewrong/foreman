package integrate

import (
	"strings"
	"testing"
)

// test:pr-body-must-match (D-100 ③): the body is checked against the
// project's regex list before the pull request is opened; a miss names the
// pattern, and the line the integrate review gives (pr_body_extra) is what
// makes the body pass.
func TestPrBodyMustMatch(t *testing.T) {
	must := []string{`^Contracts: (unchanged|\S+ r\d+->r\d+)$`, `(?i)^closes #\d+$`}
	goal := "Add the quote cache."
	probs, err := BodyProblems(goal, must)
	if err != nil || len(probs) != 2 {
		t.Fatalf("a bare goal matches neither pattern: %q, %v", probs, err)
	}
	if !strings.Contains(probs[0], "Contracts") {
		t.Errorf("the reason must name the pattern: %q", probs[0])
	}

	body := JoinBody(goal, "Contracts: unchanged\r\nCloses #12")
	if probs, err = BodyProblems(body, must); err != nil || len(probs) != 0 {
		t.Errorf("body %q with the extra lines: %q, %v", body, probs, err)
	}
	// Anchors work per line, not per body.
	if probs, _ = BodyProblems("Contracts: unchanged and more\nCloses #1", must); len(probs) != 1 {
		t.Errorf("a line with trailing text must not match ^...$: %q", probs)
	}
	if got := JoinBody(goal, "  \n"); got != goal {
		t.Errorf("an empty extra leaves the body alone: %q", got)
	}
	if _, err = BodyProblems(goal, []string{"("}); err == nil {
		t.Error("an invalid pattern must be an error")
	}
	if probs, err = BodyProblems("anything", nil); err != nil || len(probs) != 0 {
		t.Errorf("no patterns, no problems: %q, %v", probs, err)
	}
}
