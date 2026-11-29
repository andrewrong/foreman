package context

import (
	"fmt"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

func notebookInput(n int) model.RescueInput {
	in := model.RescueInput{RunID: "r9", Scope: "step", StepID: "R-p-1/S2", Title: "t", Goal: "Sum adds ints",
		Outcome:        []model.Acceptance{{ID: "A1", EARS: "Sum(1,2) returns 3"}},
		Boundaries:     []string{"no new deps"},
		StepAcceptance: []model.Acceptance{{ID: "A1", EARS: "Sum(1,2) returns 3"}},
		Triggers:       []string{"check_fail on R-p-1/S2 (S51)"},
		Failure:        &model.RescueFailure{StepID: "R-p-1/S2", FailingTests: []string{"TestSum"}},
		Findings:       []model.RescueFinding{{ID: "F1", Location: "sum.go:3", Problem: "wrong"}}}
	var log []string
	for i := 1; i <= 200; i++ {
		log = append(log, fmt.Sprintf("log %d", i))
	}
	in.Failure.LogTail = strings.Join(log, "\n")
	for i := 1; i <= n; i++ {
		id := fmt.Sprintf("R-p-1/S%d", i)
		in.Steps = append(in.Steps, model.RescueStep{ID: id, Type: "build", Goal: "goal " + id, State: "waiting", Stage: "code"})
		in.Runs = append(in.Runs, model.RescueRunLine{ID: fmt.Sprintf("r%d", i), StepID: id, Role: "coder", Model: "sonnet", Outcome: "check_failed",
			Note: fmt.Sprintf("note %d %s", i, strings.Repeat("x", 400))})
		in.Counters = append(in.Counters, model.RescueCounter{Scope: id, Name: "check_fail", Value: 3, Cap: 3})
	}
	return in
}

// test:rescuer-notebook-sections (D-112): the notebook has the four sections in
// order; a list over its line cap keeps the newest entries and names how many
// it left out; notes are cut to 200 characters, the log tail to 80 lines, and
// the whole stays under the token limit however much there is.
func TestRescuerNotebookSections(t *testing.T) {
	t.Parallel()
	out := RenderRescuer(notebookInput(60))
	last := -1
	for _, h := range []string{"## 1. Goal and constraints", "## 2. Key decisions", "## 3. Roads ruled out", "## 4. Current state", "## Writing result.json"} {
		i := strings.Index(out, h)
		if i < 0 || i < last {
			t.Fatalf("section %q missing or out of order in\n%s", h, out)
		}
		last = i
	}
	for _, want := range []string{"(30 earlier entries omitted)", "R-p-1/S60", "log 200\n", "TestSum", "F1 at sum.go:3", "check_fail on R-p-1/S2"} {
		if !strings.Contains(out, want) {
			t.Errorf("notebook lacks %q", want)
		}
	}
	if strings.Contains(out, "R-p-1/S1:") || strings.Contains(out, "log 120\n") || !strings.Contains(out, "log 121\n") {
		t.Error("oldest entries kept or log tail is not the last 80 lines")
	}
	if strings.Contains(out, strings.Repeat("x", 201)) || !strings.Contains(out, "note 60 ") {
		t.Error("run notes are not cut to the first 200 characters of the line")
	}
	if len(out)/4 > MaxRescuerTokens {
		t.Errorf("notebook is about %d tokens, limit %d", len(out)/4, MaxRescuerTokens)
	}
	small := RenderRescuer(notebookInput(2))
	if strings.Contains(small, "omitted") {
		t.Error("a short notebook reports omitted entries")
	}
}
