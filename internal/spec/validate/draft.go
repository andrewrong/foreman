package validate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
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
	return DraftFor(d, LocalEnv{})
}

// DraftFor is Draft for a project whose local check provides env: a local
// acceptance command that needs more than that is rejected (D-296).
func DraftFor(d model.Draft, env LocalEnv) ([]string, model.Requirement, []model.Step) {
	var problems []string
	var req model.Requirement
	var steps []model.Step
	if d.Parts != nil {
		problems, req, steps = bundleFor(d, env)
	} else {
		problems, req, steps = draftFor(d, env, splitDraft)
	}
	return append(problems, privacyProblems(d, env)...), req, steps
}

// draftFor is DraftFor for one draft body; split is the advice its size
// rejections give.
func draftFor(d model.Draft, env LocalEnv, split string) ([]string, model.Requirement, []model.Step) {
	problems, after, prio := header(d)
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	req := model.Requirement{ID: d.ReqID, After: after, Kind: model.KindFeature, Source: model.SourceOwner, Priority: prio,
		SpecVersion: 1, Spec: d.Spec, Branch: "foreman/" + d.ReqID, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: d.Size}
	for _, e := range Requirement(req) {
		add("%s", e.Error())
	}
	problems = append(problems, splitProblems(d, split)...)
	problems = append(problems, localEnvProblems(d.Spec.Outcome, env)...)
	problems = append(problems, textProblems(d, env)...)
	problems = append(problems, ciNameProblems(d.Spec.Outcome, env)...)
	problems = append(problems, remoteRefProblems(d.Spec.Outcome)...)
	problems = append(problems, sampleProblems(d.Inputs, env)...)
	problems = append(problems, designProblems(d.Design)...)
	req.Spec.Design = slices.Clone(d.Design)
	req.Spec.Inputs, req.Spec.Assumptions = slices.Clone(d.Inputs), slices.Clone(d.Assumptions)
	req.Spec.Sizing = &model.Sizing{Kind: d.Kind, Layers: slices.Clone(d.Layers), EstLines: d.EstLines,
		Large: d.EstLines >= LargeEstLines && d.EstLines <= MaxEstLines}
	var steps []model.Step
	if d.Size == model.SizeS {
		ss, ssProblems := singleSteps(d)
		problems = append(problems, ssProblems...)
		steps = ss
	} else {
		steps = []model.Step{wholeRequirementStep(d)} // D-220: m and l are one coder session too
	}
	return problems, req, steps
}

// header checks the fields a plain draft and a bundle share (D-593 1): schema
// version, ready, open questions, after and priority. It returns the problems,
// the after edges with until filled in and the priority (P2 when absent or bad).
func header(d model.Draft) ([]string, []model.After, model.Priority) {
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
	after, shape := AfterShape(d.ReqID, d.After)
	problems = append(problems, shape...)
	prio := model.P2
	if d.Priority != "" {
		if prio = model.Priority(d.Priority); !slices.Contains([]model.Priority{model.P0, model.P1, model.P2, model.P3}, prio) {
			add("priority: %q is not one of P0, P1, P2, P3", d.Priority)
			prio = model.P2
		}
	}
	return problems, after, prio
}

// wholeRequirementStep is the one build step of a size m or l draft (D-220):
// no planner runs before the build, so the step is the requirement itself. Its
// goal is the spec goal (not held to the 300 characters of an explicit
// single_step: the spec goal allows 500), it accepts every outcome and touches
// the modules the spec names (possibly none: a new module, D-070).
func wholeRequirementStep(d model.Draft) model.Step {
	st := model.Step{ReqID: d.ReqID, Type: model.StepBuild, Goal: d.Spec.Goal}
	for _, o := range d.Spec.Outcome {
		st.Acceptance = append(st.Acceptance, o.ID)
	}
	for _, r := range d.Spec.Current {
		if !slices.Contains(st.Touches, r.Module) {
			st.Touches = append(st.Touches, r.Module)
		}
	}
	return st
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

// MaxAfter is the most prerequisites a requirement lists (D-188).
const MaxAfter = 8

// AfterShape checks the part of `after` that needs no database (D-188): at most
// MaxAfter edges, each a requirement id of the requirement's own project, none
// repeated and none the requirement itself, until merged (the default;
// deployed is phase 3 and refused). It returns the edges with until filled in.
func AfterShape(self string, after []model.After) ([]model.After, []string) {
	var problems []string
	if len(after) > MaxAfter {
		problems = append(problems, fmt.Sprintf("after: %d prerequisites, at most %d", len(after), MaxAfter))
	}
	seen := map[string]bool{}
	out := make([]model.After, 0, len(after))
	for _, e := range after {
		id := e.Req
		switch e.Until {
		case "", model.UntilMerged:
		case "deployed":
			problems = append(problems, fmt.Sprintf("after: %q until=deployed is not supported yet (phase 3); use until=merged", id))
		default:
			problems = append(problems, fmt.Sprintf("after: %q until=%q is not supported (only merged)", id, e.Until))
		}
		switch {
		case id == self:
			problems = append(problems, fmt.Sprintf("after: %q is the requirement itself", id))
		case model.ProjectOf(id) == "" || strings.Contains(id, "/"):
			problems = append(problems, fmt.Sprintf("after: %q is not a requirement id (R-<project>-<n>)", id))
		case model.ProjectOf(id) != model.ProjectOf(self):
			problems = append(problems, fmt.Sprintf("after: %q is in another project than %q", id, self))
		case seen[id]:
			problems = append(problems, fmt.Sprintf("after: %q is listed twice", id))
		}
		seen[id] = true
		out = append(out, model.After{Req: id, Until: model.UntilMerged})
	}
	return out, problems
}
