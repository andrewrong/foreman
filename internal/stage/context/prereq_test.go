package context

import (
	"strings"
	"testing"
)

// test:context-names-merged-prerequisites (D-512): a coder is told which
// prerequisites of the requirement are merged, as which commit, and how to find
// them in the history; the commit subject is the requirement title, so the id
// is not in it (R-optdesk-293 reported R-299 "not in the history" while it was).
func TestContextNamesMergedPrerequisites(t *testing.T) {
	in := sample()
	in.Prereqs = []Prereq{{ID: "R-optdesk-299", SHA: "c535d8d4a1b2"}}
	out := Render(in)
	at := idx(out, "## Prerequisites")
	if at < 0 {
		t.Fatalf("no prerequisites section in\n%s", out)
	}
	sec := out[at:]
	for _, want := range []string{"R-optdesk-299", "c535d8d4a1b2", "git merge-base --is-ancestor c535d8d4a1b2 HEAD", "Requirement R-optdesk-299", "do not report spec_conflict"} {
		if !strings.Contains(sec, want) {
			t.Errorf("prerequisites section lacks %q:\n%s", want, sec)
		}
	}
	in.Prereqs = []Prereq{{ID: "R-optdesk-300"}} // merge commit unknown: still told it is merged
	if sec := Render(in); !strings.Contains(sec, "R-optdesk-300") || strings.Contains(sec, "merge-base --is-ancestor  HEAD") {
		t.Errorf("a prerequisite without a commit is worded wrongly:\n%s", sec)
	}
	in.Prereqs = nil
	if strings.Contains(Render(in), "## Prerequisites") {
		t.Error("a requirement without merged prerequisites got a section")
	}
	in.Prereqs, in.Role = []Prereq{{ID: "R-optdesk-299"}}, "reviewer"
	if strings.Contains(Render(in), "## Prerequisites") {
		t.Error("the reviewer got a prerequisites section")
	}
}
