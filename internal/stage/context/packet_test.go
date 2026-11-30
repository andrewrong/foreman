package context

import (
	"strings"
	"testing"
)

// test:reviewer-context-renders-packet (D-155): the reviewer's context.md has
// the checks, the changed files, the diff with its context mode and the
// symbol usages; a coder's context.md has none of those sections.
func TestReviewerContextRendersPacket(t *testing.T) {
	in := sample()
	in.Role = "reviewer"
	in.Checks, in.Stat, in.DiffMode = "L0 passed", " sum.go | 2 +-", "whole changed functions"
	in.Diff, in.Refs = "+func Sum() {}", "Sum (1 lines):\n  main.go:3: Sum()"
	out := Render(in)
	for _, want := range []string{"## Checks already done", "L0 passed", "## Changed files", "sum.go | 2", "context: whole changed functions", "+func Sum() {}", "## Where the changed symbols are used", "main.go:3"} {
		if !strings.Contains(out, want) {
			t.Errorf("reviewer context lacks %q", want)
		}
	}
	in.Role = "coder"
	if out := Render(in); strings.Contains(out, "Checks already done") || strings.Contains(out, "Changed files") {
		t.Errorf("coder context carries the review packet:\n%s", out)
	}
}
