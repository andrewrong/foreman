package context

import (
	"fmt"
	"strings"
	"testing"
)

func sample() Input {
	return Input{
		Role: "coder", Constitution: "C-01 only state writes", Goal: "add Sum",
		Outcome:    []Acc{{"A1", "the system shall add"}},
		Boundaries: []string{"no new deps"},
		StepID:     "r1/S1", StepGoal: "implement Sum", StepAcceptance: []StepAcc{{"A1", "Sum(1,2)=3", "test", "Sum adds two ints"}},
		Others:      []StepLine{{"r1/S2", "integrate", "open PR", "waiting"}},
		Discoveries: []string{"X1 answer: go 1.21"},
		Resources:   []string{"hosts: proxy.golang.org"},
		Files:       []string{"sum.go"},
		Rules:       []string{"gofmt"},
		Headroom:    []string{"root: 12/3000 non-test lines"},
	}
}

func idx(s, sub string) int { return strings.Index(s, sub) }

func TestContextSectionOrderStableFirst(t *testing.T) {
	out := Render(sample())
	order := []string{"## Constitution", "## Language rules", "## Requirement", "## Current step r1/S1",
		"## Other steps", "## Discoveries", "## Available resources", "## Relevant files", "## Package headroom"}
	last := -1
	for _, h := range order {
		i := idx(out, h)
		if i < 0 {
			t.Fatalf("missing %q in\n%s", h, out)
		}
		if i < last {
			t.Fatalf("%q out of order", h)
		}
		last = i
	}
}

func TestContextRendersPreviousFailureTailCut(t *testing.T) {
	in := sample()
	var lines []string
	for i := 1; i <= 200; i++ {
		lines = append(lines, fmt.Sprintf("log line %d", i))
	}
	in.LastFailure = &Failure{FailingTests: []string{"TestSum"}, LogTail: strings.Join(lines, "\n")}
	out := Render(in)
	if !strings.Contains(out, "TestSum") || !strings.Contains(out, "log line 200") {
		t.Fatalf("failure missing:\n%s", out)
	}
	if strings.Contains(out, "log line 120\n") || !strings.Contains(out, "log line 121\n") {
		t.Errorf("tail is not exactly the last %d lines", MaxLogLines)
	}
	if idx(out, "## Previous failure") > idx(out, "## Available resources") {
		t.Error("varying content must come after stable content")
	}
}

func TestContextReviewerOmitsCoderMaterial(t *testing.T) {
	in := sample()
	in.Role = "reviewer"
	in.Diff = "+func Sum(a, b int) int { return a + b }\n"
	in.LastFailure = &Failure{LogTail: "coder-note-leak"}
	in.OpenFindings = []FindingLine{{"F1", "blocking", "a.go:3", "bad", "fixed"}}
	out := Render(in)
	for _, banned := range []string{"X1 answer", "coder-note-leak", "## Other steps", "## Relevant files"} {
		if strings.Contains(out, banned) {
			t.Errorf("reviewer context contains %q", banned)
		}
	}
	for _, want := range []string{"Goal: add Sum", "Sum(1,2)=3", "return a + b", "F1 [blocking]"} {
		if !strings.Contains(out, want) {
			t.Errorf("reviewer context lacks %q", want)
		}
	}
}

func TestReviewerSeesBoundaries(t *testing.T) {
	in := sample()
	in.Role = "reviewer"
	in.Boundaries = []string{"do not delete testdata/fixtures"}
	out := Render(in)
	if !strings.Contains(out, "Boundaries:\n- do not delete testdata/fixtures") {
		t.Errorf("reviewer context lacks the boundaries:\n%s", out)
	}
	if idx(out, "Boundaries:") > idx(out, "## Current step") {
		t.Error("boundaries belong to the requirement section")
	}
	in.Boundaries = nil
	if strings.Contains(Render(in), "Boundaries:") {
		t.Error("empty boundaries must not render a heading")
	}
}

func TestPreviousAttemptsSectionCoderOnly(t *testing.T) {
	in := sample()
	in.Attempts = []Attempt{{"check_failed", "second note"}, {"check_failed", "first note"}}
	out := Render(in)
	if idx(out, "## Previous attempts") < 0 || idx(out, "second note") > idx(out, "first note") || idx(out, "first note") < 0 {
		t.Fatalf("attempts section missing or misordered:\n%s", out)
	}
	in.Role = "reviewer"
	if out := Render(in); strings.Contains(out, "Previous attempts") || strings.Contains(out, "second note") {
		t.Fatalf("reviewer context carries notes:\n%s", out)
	}
	if out := Render(sample()); strings.Contains(out, "Previous attempts") {
		t.Fatal("section rendered without attempts")
	}
}

func TestContextRestatesRepeatedRefusals(t *testing.T) {
	in := sample()
	in.LastFailure = &Failure{FailingTests: []string{"privguard"}, LogTail: "refused", Repeats: []string{"- fixtures/m.json:9: email [P2] was already refused 1 earlier time(s)"}}
	out := Render(in)
	i, j := idx(out, "## Previous failure"), idx(out, "Refused again, do not repeat these:")
	if i < 0 || j < i || idx(out, "- fixtures/m.json:9") < j {
		t.Fatalf("restatement missing or misplaced:\n%s", out)
	}
}

// test:context-carries-change-and-verify-detail (D-182): the coder's context
// has spec.change, the verify kind and detail of the step's acceptance and, for
// a multi-step requirement, says the change covers the whole requirement; the
// reviewer's form has no verify detail (its Change list is D-632, below).
func TestContextCarriesChangeAndVerifyDetail(t *testing.T) {
	in := sample()
	in.Change = []string{"mise.toml: add the go-arch-lint line", "sum.go"}
	out := Render(in)
	for _, want := range []string{"Change:", "- mise.toml: add the go-arch-lint line", "verify (test): Sum adds two ints",
		"The change list covers the whole requirement; you do only the current step r1/S1"} {
		if !strings.Contains(out, want) {
			t.Errorf("coder context lacks %q:\n%s", want, out)
		}
	}
	if i := idx(out, "Change:"); i < idx(out, "## Requirement") || i > idx(out, "## Current step") {
		t.Errorf("Change is not in the stable Requirement section:\n%s", out)
	}
	in.Others = nil
	if out := Render(in); strings.Contains(out, "covers the whole requirement") {
		t.Errorf("a single-step requirement gets the multi-step note:\n%s", out)
	}
	in.Role = "reviewer"
	if out := Render(in); strings.Contains(out, "verify (test)") {
		t.Errorf("reviewer context has the verify detail:\n%s", out)
	}
}

// test:reviewer-context-carries-change (D-632): the reviewer's form lists every
// spec.change item in the coder's order inside the Requirement section, without
// the sentence addressed to a coder's session; an empty list renders nothing.
func TestReviewerContextCarriesChange(t *testing.T) {
	in := sample()
	in.Role = "reviewer"
	in.Change = []string{"mise.toml: add the go-arch-lint line", "sum.go: add Sum"}
	out := Render(in)
	if !strings.Contains(out, "Change:\n- mise.toml: add the go-arch-lint line\n- sum.go: add Sum\n") {
		t.Fatalf("reviewer context lacks the change list:\n%s", out)
	}
	if i := idx(out, "Change:"); i < idx(out, "## Requirement") || i > idx(out, "## Current step") {
		t.Errorf("Change is not in the Requirement section:\n%s", out)
	}
	if strings.Contains(out, "you do only the current step") {
		t.Errorf("the reviewer got the coder's session note:\n%s", out)
	}
	in.Change = nil
	if out := Render(in); strings.Contains(out, "Change:") {
		t.Errorf("an empty change list renders a heading:\n%s", out)
	}
}
