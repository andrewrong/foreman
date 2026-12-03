package validate

import (
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

func readyDraft() model.Draft {
	return model.Draft{SchemaVersion: 1, ReqID: "R-p-1", Size: model.SizeS, Ready: true,
		Kind: "behavior", Layers: []string{"compute"}, EstLines: 100,
		Spec: model.Spec{Title: "t", Goal: "g", Change: []string{"c"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "系统应当记录每次转移", Verify: model.VerifyReading, VerifyDetail: "read the log"}}},
		SingleStep: &model.SingleStep{Goal: "log transitions", Acceptance: []string{"A1"}, Touches: []string{"state"}}}
}

// The inbox and the intake share one check of a ready draft: a good size s
// draft yields its requirement and its single step, a bad one every problem.
func TestDraftValidation(t *testing.T) {
	problems, req, steps := Draft(readyDraft())
	if len(problems) != 0 || req.Status != model.StatusSubmitted || req.Branch != "foreman/R-p-1" || len(steps) != 1 || steps[0].ReqID != "R-p-1" {
		t.Fatalf("good draft: %v %+v %+v", problems, req, steps)
	}
	m := readyDraft()
	m.Size, m.SingleStep = model.SizeM, nil
	problems, _, steps = Draft(m)
	if len(problems) != 0 || len(steps) != 1 || steps[0].Goal != "g" || !slices.Equal(steps[0].Acceptance, []string{"A1"}) || steps[0].Type != model.StepBuild {
		t.Errorf("size m gets one step made from the requirement (D-220): %v %+v", problems, steps)
	}
	cases := map[string]func(*model.Draft){
		"ready: must be true":                 func(d *model.Draft) { d.Ready = false },
		"open_questions: must be empty":       func(d *model.Draft) { d.OpenQuestions = []string{"?"} },
		"schema_version: 2":                   func(d *model.Draft) { d.SchemaVersion = 2 },
		"single_step: required when size is":  func(d *model.Draft) { d.SingleStep = nil },
		"is not an id in spec.outcome":        func(d *model.Draft) { d.SingleStep.Acceptance = []string{"A9"} },
		"single_step.touches: needs at least": func(d *model.Draft) { d.SingleStep.Touches = nil },
		"single_step.goal: required":          func(d *model.Draft) { d.SingleStep.Goal = " " },
		"outcome":                             func(d *model.Draft) { d.Spec.Outcome = nil },
	}
	for want, mutate := range cases {
		d := readyDraft()
		mutate(&d)
		if problems, _, _ := Draft(d); !strings.Contains(strings.Join(problems, "\n"), want) {
			t.Errorf("want a problem containing %q, got %v", want, problems)
		}
	}
}

func TestDecodeDraftIsStrict(t *testing.T) {
	for _, raw := range []string{`{"schema_version":1,"extra":1}`, `{"schema_version":1} {"x":1}`, `[`, ``} {
		if _, err := DecodeDraft([]byte(raw)); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	if d, err := DecodeDraft([]byte(`{"schema_version":1,"req_id":"R-p-1","size":"m"}`)); err != nil || d.Size != model.SizeM {
		t.Errorf("minimal draft: %+v %v", d, err)
	}
}
