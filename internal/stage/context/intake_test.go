package context

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

// D-091 for the intake: context.md states the run and draft ids, describes
// every field of draft.json and of the Spec, carries an example that
// foremand itself accepts as a ready draft, and refers only to files the
// session can read or write.
func TestIntakeContextSelfContained(t *testing.T) {
	in := model.IntakeInput{RunID: "r7", Project: "demo", ReqID: "R-demo-4", Constitution: "C-01: example rule.",
		Draft: `{"schema_version":1}`, Problems: []string{"outcome: needs at least 1 item"},
		Turns: []model.IntakeTurn{{Seq: 1, Speaker: model.SpeakerOwner, Text: "add a flag\nplease"},
			{Seq: 2, Speaker: model.SpeakerIntake, Text: "which one?"}, {Seq: 3, Speaker: model.SpeakerOwner, Text: "the cli one", New: true}}}
	out := RenderIntake(in)
	for _, want := range []string{"`run_id` = `r7`", "`req_id` = `R-demo-4`", "[3] Owner (new: answer this): the cli one", "[2] You: which one?",
		"Fix this first", "outcome: needs at least 1 item", "C-01: example rule."} {
		if !strings.Contains(out, want) {
			t.Errorf("context.md lacks %q", want)
		}
	}
	for _, lines := range [][]string{intakeDraftFieldLines, intakeSpecFieldLines, intakeOutcomeFieldLines} {
		for _, l := range lines {
			if name, _, _ := strings.Cut(strings.TrimPrefix(l, "- `"), "`"); !strings.Contains(out, "`"+name+"`") {
				t.Errorf("field %s is not described in context.md", name)
			}
		}
	}
	blocks := jsonBlock.FindAllStringSubmatch(out, -1)
	if len(blocks) != 2 {
		t.Fatalf("want the draft so far and the example in context.md, found %d json blocks", len(blocks))
	}
	m := blocks[1] // the example comes last
	d, err := validate.DecodeDraft([]byte(m[1]))
	if err != nil {
		t.Fatalf("the example is not a draft.json: %v", err)
	}
	if problems, _, steps := validate.Draft(d); len(problems) != 0 || len(steps) != 1 || d.ReqID != "R-demo-4" {
		t.Errorf("the example in context.md is rejected by the validator: %v (req_id %q)\n%s", problems, d.ReqID, m[1])
	}
	readable := map[string]bool{"context.md": true, "draft.json": true, "reply.md": true}
	// What the example's content mentions is illustrative, not an instruction.
	for _, text := range []string{IntakePrompt(), jsonBlock.ReplaceAllString(out, "")} {
		for _, ref := range fileRef.FindAllString(text, -1) {
			if !readable[ref] {
				t.Errorf("refers to %s, which the session cannot read", ref)
			}
		}
	}
}

// The conversation shown to a session is bounded: the draft holds what the
// older turns settled.
func TestIntakeContextShowsNewestTurnsOnly(t *testing.T) {
	in := model.IntakeInput{RunID: "r7", Project: "demo", ReqID: "R-demo-4"}
	for i := 1; i <= 50; i++ {
		in.Turns = append(in.Turns, model.IntakeTurn{Seq: i, Speaker: model.SpeakerOwner, Text: "more"})
	}
	got := RenderIntake(in)
	if strings.Contains(got, "[1] Owner") || !strings.Contains(got, "[50] Owner") || !strings.Contains(got, "[21] Owner") || strings.Contains(got, "[20] Owner") {
		t.Error("only the newest 30 turns are shown")
	}
}
