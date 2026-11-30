package context

import (
	"strings"
	"testing"
)

// test:reviewer-context-renders-packet (D-155, D-162): the reviewer's
// context.md has the checks, the changed files and the diff; a whole diff
// carries no cut note; a coder's context.md has none of those sections.
func TestReviewerContextRendersPacket(t *testing.T) {
	in := sample()
	in.Role = "reviewer"
	in.Checks, in.Stat = "L0 passed", " sum.go | 2 +-"
	in.Diff, in.Range = "+func Sum() {}", "abc123...def456"
	out := Render(in)
	for _, want := range []string{"## Checks already done", "L0 passed", "## Changed files", "sum.go | 2", "## Diff since last review", "+func Sum() {}", "git diff abc123...def456"} {
		if !strings.Contains(out, want) {
			t.Errorf("reviewer context lacks %q", want)
		}
	}
	if strings.Contains(out, "Diff cut") || strings.Contains(out, "symbols are used") {
		t.Errorf("a whole diff must not carry a cut note or a usage section:\n%s", out)
	}
	in.Role = "coder"
	if out := Render(in); strings.Contains(out, "Checks already done") || strings.Contains(out, "Changed files") {
		t.Errorf("coder context carries the review packet:\n%s", out)
	}
}

// test:reviewer-context-lists-omitted-files (D-162): a cut diff is announced
// as not the whole change, every omitted file is listed with its changed
// lines, and the reviewer is told to read them itself.
func TestReviewerContextListsOmittedFiles(t *testing.T) {
	in := sample()
	in.Role = "reviewer"
	in.Diff = "diff of small.go"
	in.Truncated = true
	in.Omitted = []Omitted{{Path: "internal/big.go", Added: 400, Deleted: 12}, {Path: "logo.png", Added: -1, Deleted: -1}}
	out := Render(in)
	for _, want := range []string{"## Diff cut: files not shown", "NOT the whole change", "read them yourself", "- internal/big.go (+400 -12)", "- logo.png (binary)"} {
		if !strings.Contains(out, want) {
			t.Errorf("cut packet lacks %q:\n%s", want, out)
		}
	}
}

// test:reviewer-result-section-reviewer-fields (D-162): the reviewer's
// "Writing result.json" section lists only the fields a reviewer uses.
func TestReviewerResultSectionReviewerFields(t *testing.T) {
	in := sample()
	in.Role = "reviewer"
	out := Render(in)
	for _, want := range []string{"`verdict`", "`findings`", "`closed_findings`", "`foreman_defect`", "`discoveries`"} {
		if !strings.Contains(out, want) {
			t.Errorf("reviewer result section lacks %s", want)
		}
	}
	for _, not := range []string{"`commits`", "`acceptance` (", "`guidance`", "`decision`", "`ask`"} {
		if strings.Contains(out, not) {
			t.Errorf("reviewer result section has the field of another role: %s", not)
		}
	}
	in.Role = "coder"
	if out := Render(in); !strings.Contains(out, "`commits`") {
		t.Error("the coder's result section must still list commits")
	}
}
