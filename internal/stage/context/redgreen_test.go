package context

import (
	"strings"
	"testing"
)

// test:reviewer-context-lists-red-green-warning (D-300): the red-green proof is
// advisory, so the reviewer's context carries the check's warning lines and is
// told the call is theirs; a coder's context.md has no such section.
func TestReviewerContextListsRedGreenWarning(t *testing.T) {
	in := sample()
	in.Role = "reviewer"
	in.Diff = "+x"
	in.RedGreenWarning = []string{"red-green not proven: test TestSum at abc123 already passes", "No-Red (the coder's reason why red was not possible): Sum already existed"}
	out := Render(in)
	for _, want := range []string{"## Red-green not proven", "- red-green not proven: test TestSum at abc123 already passes", "- No-Red (the coder's reason why red was not possible): Sum already existed", "advisory", "request changes"} {
		if !strings.Contains(out, want) {
			t.Errorf("reviewer context lacks %q:\n%s", want, out)
		}
	}
	in.Role = "coder"
	if out := Render(in); strings.Contains(out, "Red-green not proven") {
		t.Errorf("coder context carries the warning section:\n%s", out)
	}
	in.Role = "reviewer"
	in.RedGreenWarning = nil
	if out := Render(in); strings.Contains(out, "Red-green not proven") {
		t.Errorf("a proven history still gets the warning section:\n%s", out)
	}
}
