package context

import (
	"strings"
	"testing"
)

// test:context-carries-bug-observed (D-358): the coder's context of a bug
// requirement has spec.bug in the Requirement section (observed with its log
// excerpt, expected, repro); the reviewer's form has none of it.
func TestContextCarriesBugObserved(t *testing.T) {
	in := sample()
	in.Bug = &Bug{Observed: "Workflow runs failed.\nLog excerpt:\ninitdb: shmget: No space left on device", Expected: "every run succeeds", Repro: []string{"open the failing run"}}
	out := Render(in)
	for _, want := range []string{"Bug:", "initdb: shmget: No space left on device", "Expected: every run succeeds", "- open the failing run"} {
		if !strings.Contains(out, want) {
			t.Errorf("coder context lacks %q:\n%s", want, out)
		}
	}
	if i := idx(out, "Bug:"); i < idx(out, "## Requirement") || i > idx(out, "## Current step") {
		t.Errorf("Bug is not in the Requirement section:\n%s", out)
	}
	in.Role = "reviewer"
	rev := Render(in)
	for _, no := range []string{"Bug:", "shmget", "every run succeeds"} {
		if strings.Contains(rev, no) {
			t.Errorf("reviewer context has %q", no)
		}
	}
	if strings.Contains(Render(sample()), "Bug:") {
		t.Error("Bug section rendered without a bug")
	}
}
