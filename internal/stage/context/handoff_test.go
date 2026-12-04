package context

import (
	"strings"
	"testing"
)

// test:repair-handoff-note-sections (D-301): a fresh repair session is told the
// reason, the branch change, the requirement and what the last round tried.
func TestRepairHandoffNoteSections(t *testing.T) {
	in := sample()
	in.Handoff = &Handoff{Kind: "check_fail", Round: 1, Range: "aaa..bbb",
		Stat: " sum.go | 4 ++--\n 1 file changed, 2 insertions(+), 2 deletions(-)"}
	in.LastFailure = &Failure{FailingTests: []string{"TestSum"}, LogTail: "sum_test.go:9: got 4 want 3"}
	in.Attempts = []Attempt{{Outcome: "ok", Note: "wrote Sum with an off-by-one"}}
	out := Render(in)
	at := idx(out, "## Handoff note")
	if at < 0 {
		t.Fatalf("no handoff note in\n%s", out)
	}
	note := out[at:]
	for _, want := range []string{
		"### Why this round started", "checks failed", "TestSum",
		"### Branch change against the base", "aaa..bbb", "sum.go | 4 ++--",
		"### Original requirement", "add Sum", "A1: the system shall add", "A1: Sum(1,2)=3",
		"### What the previous round tried", "wrote Sum with an off-by-one",
	} {
		if !strings.Contains(note, want) {
			t.Errorf("handoff note lacks %q:\n%s", want, note)
		}
	}
	if strings.Count(out, "wrote Sum with an off-by-one") != 1 {
		t.Errorf("the previous attempt is told twice:\n%s", out)
	}
	// reviewers and plain sessions get no note
	in.Handoff = nil
	if strings.Contains(Render(in), "## Handoff note") {
		t.Error("a session without a handoff got a note")
	}
	in.Handoff, in.Role = &Handoff{Kind: "check_fail"}, "reviewer"
	if strings.Contains(Render(in), "## Handoff note") {
		t.Error("the reviewer got a handoff note")
	}
}

func TestRepairHandoffNoteCapped(t *testing.T) {
	in := sample()
	in.Handoff = &Handoff{Kind: "review_changes", Stat: strings.Repeat("x", 3*MaxHandoffBytes)}
	out := Render(in)
	if strings.Count(out, "x") > MaxHandoffBytes+200 {
		t.Fatalf("stat not capped: %d bytes", len(out))
	}
}
