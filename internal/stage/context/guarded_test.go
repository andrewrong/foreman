package context

import (
	"strings"
	"testing"
)

// test:reviewer-told-guarded-paths-approved-at-merge (D-555): the reviewer packet
// names the changed guarded files, from program data, and says the owner is asked
// at merge, even when the requirement's own boundary (old text) says approval is
// needed; a change with no guarded file carries no such section.
func TestReviewerToldGuardedPathsApprovedAtMerge(t *testing.T) {
	in := sample()
	in.Role = "reviewer"
	in.Boundaries = []string{"changes under .github need the owner's approval (D-436)."}
	in.Diff = "diff of ci.yml"
	in.Guarded = []string{".github/workflows/ci.yml", "spec/guardrails.yaml"}
	out := Render(in)
	i := idx(out, "## Guarded paths")
	if i < 0 {
		t.Fatalf("reviewer context has no guarded-paths section:\n%s", out)
	}
	sec := out[i:]
	for _, want := range []string{"- .github/workflows/ci.yml", "- spec/guardrails.yaml", "at merge", "not a finding", "review their content in full"} {
		if !strings.Contains(sec, want) {
			t.Errorf("guarded-paths section lacks %q:\n%s", want, sec)
		}
	}
	in.Guarded = nil
	if strings.Contains(Render(in), "Guarded paths") {
		t.Error("a change with no guarded file must not carry the section")
	}
}

// test:coder-told-guarded-paths-approved-at-merge (D-555): the coder is told the owner
// approves guarded paths at merge and that no access_request is needed.
func TestCoderToldGuardedPathsApprovedAtMerge(t *testing.T) {
	out := Render(sample())
	i := idx(out, "## Guarded paths")
	if i < 0 {
		t.Fatalf("coder context has no guarded-paths section:\n%s", out)
	}
	for _, want := range []string{"at merge", "access_request"} {
		if !strings.Contains(out[i:], want) {
			t.Errorf("coder guarded-paths section lacks %q:\n%s", want, out[i:])
		}
	}
}
