package validate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// DraftSchemaVersion is the draft.json version foremand accepts.
const DraftSchemaVersion = 1

// DecodeDraft reads a draft.json strictly: unknown fields and trailing data
// are errors.
func DecodeDraft(raw []byte) (model.Draft, error) {
	var d model.Draft
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return d, fmt.Errorf("draft.json: %w", err)
	}
	if dec.More() {
		return d, fmt.Errorf("draft.json: trailing data after the JSON object")
	}
	return d, nil
}

// Draft is the complete check of a draft that claims ready=true
// (protocol-intake.yaml, D-092): the file-level rules, the whole Requirement
// (E-REQ, E-SPEC) and, for size s, the single step. It returns every problem;
// with none it also returns the Requirement and the steps to store. The
// caller adds what needs the database (the req_id's prefix and whether it is
// taken).
func Draft(d model.Draft) ([]string, model.Requirement, []model.Step) {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if d.SchemaVersion != DraftSchemaVersion {
		add("schema_version: %d is not supported (want %d)", d.SchemaVersion, DraftSchemaVersion)
	}
	if !d.Ready {
		add("ready: must be true")
	}
	if len(d.OpenQuestions) > 0 {
		add("open_questions: must be empty, has %d", len(d.OpenQuestions))
	}
	req := model.Requirement{ID: d.ReqID, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2,
		SpecVersion: 1, Spec: d.Spec, Branch: "foreman/" + d.ReqID, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: d.Size}
	for _, e := range Requirement(req) {
		add("%s", e.Error())
	}
	var steps []model.Step
	if d.Size == model.SizeS {
		ss, ssProblems := singleSteps(d)
		problems = append(problems, ssProblems...)
		steps = ss
	}
	return problems, req, steps
}

// singleSteps is the fast lane (D-046): the one build step of single_step. The
// integrate step is not created here: DT-2 creates it once the build step is
// done and every outcome is covered, the same way for every size.
func singleSteps(d model.Draft) ([]model.Step, []string) {
	ss := d.SingleStep
	if ss == nil {
		return nil, []string{"single_step: required when size is s"}
	}
	var problems []string
	if strings.TrimSpace(ss.Goal) == "" {
		problems = append(problems, "single_step.goal: required")
	} else if n := len([]rune(ss.Goal)); n > 300 {
		problems = append(problems, fmt.Sprintf("single_step.goal: %d characters, at most 300 (E-STEP.goal)", n))
	}
	if len(ss.Acceptance) < 1 {
		problems = append(problems, "single_step.acceptance: needs at least 1 item (E-STEP.acceptance)")
	}
	ids := map[string]bool{}
	for _, o := range d.Spec.Outcome {
		ids[o.ID] = true
	}
	for _, id := range ss.Acceptance {
		if !ids[id] {
			problems = append(problems, fmt.Sprintf("single_step.acceptance: %q is not an id in spec.outcome", id))
		}
	}
	if len(ss.Touches) < 1 {
		problems = append(problems, "single_step.touches: needs at least 1 module")
	}
	if len(problems) > 0 {
		return nil, problems
	}
	return []model.Step{
		{ReqID: d.ReqID, Type: model.StepBuild, Goal: ss.Goal, Acceptance: ss.Acceptance, Touches: ss.Touches},
	}, nil
}
