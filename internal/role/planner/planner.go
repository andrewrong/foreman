// Package planner judges the output of a planner Run: plan.json
// (spec/design/protocol-plan.yaml). Judge applies the validation rules that
// need only the planner's input (PV-1, PV-2, PV-5 to PV-8 and the references
// of PV-3); state.Transition re-checks the ones that need the database (PV-1
// against the Run's snapshot, PV-3 cycles, PV-9) when it applies the diff.
// Finish turns what a finished session left into the event value for the
// scheduler (MD-7: this package never calls state.Transition).
package planner

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// File is the name of the file a planner session writes in its run directory.
const File = "plan.json"

// SchemaVersion is the plan.json version foremand accepts.
const SchemaVersion = 1

var tempIDPattern = regexp.MustCompile(`^N\d+$`)

// Finish maps what a finished planner session left to an event: raw is the
// content of plan.json (nil when there is none) and ev the event the session
// machinery made of its end (usage, and infra or bad_result when no file
// exists). The result is planner_ok with the validated plan, or bad_result with
// the reasons; the scheduler sends planner_failed for anything but planner_ok.
func Finish(raw []byte, ev model.Event, in model.PlanInput) model.Event {
	if raw == nil {
		return ev
	}
	plan, err := Judge(raw, in)
	if err != nil {
		ev.Name, ev.Detail = model.EventBadResult, err.Error()
		return ev
	}
	ev.Name, ev.Plan = model.EventPlannerOK, plan
	return ev
}

// Judge decodes plan.json strictly and checks it against the planner's input.
// The error lists every problem found.
func Judge(raw []byte, in model.PlanInput) (*model.PlanDiff, error) {
	var p model.PlanDiff
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("plan.json invalid: %w", err)
	}
	if dec.More() {
		return nil, fmt.Errorf("plan.json invalid: trailing data after the JSON object")
	}
	j := judge{in: in, byID: map[string]model.PlanStepInfo{}, usedTemp: map[string]bool{}}
	for _, s := range in.Steps {
		j.byID[s.ID] = s
	}
	j.header(p)
	j.outcomes(p.SpecPatch)
	j.steps(p)
	j.coverage(p)
	if len(j.problems) > 0 {
		return nil, fmt.Errorf("plan.json invalid: %s", strings.Join(j.problems, "; "))
	}
	return &p, nil
}

type judge struct {
	in       model.PlanInput
	byID     map[string]model.PlanStepInfo
	outcome  map[string]bool // ids of the Spec after the patch
	changed  map[string]bool // outcome ids the patch changed or removed (PV-8)
	usedTemp map[string]bool
	problems []string
}

func (j *judge) add(format string, args ...any) {
	j.problems = append(j.problems, fmt.Sprintf(format, args...))
}

func (j *judge) header(p model.PlanDiff) {
	if p.SchemaVersion != SchemaVersion {
		j.add("schema_version %d is not supported (want %d)", p.SchemaVersion, SchemaVersion)
	}
	if p.RunID != j.in.RunID {
		j.add("run_id %q must be %q", p.RunID, j.in.RunID)
	}
	if p.BaseSpecVersion != j.in.SpecVersion {
		j.add("base_spec_version %d must be %d, the spec_version this plan was made from", p.BaseSpecVersion, j.in.SpecVersion)
	}
	if p.Steps == nil {
		j.add("steps is required")
	}
}

// outcomes computes the outcome ids after the patch, which outcomes it
// changed, and checks PV-7 on the entries it adds or rewrites.
func (j *judge) outcomes(patch *model.SpecPatch) {
	old := map[string]model.Acceptance{}
	j.outcome, j.changed = map[string]bool{}, map[string]bool{}
	for _, o := range j.in.Spec.Outcome {
		old[o.ID] = o
		j.outcome[o.ID] = true
	}
	if patch == nil || patch.Outcome == nil {
		return
	}
	j.outcome = map[string]bool{}
	for _, o := range *patch.Outcome {
		j.outcome[o.ID] = true
		if prev, ok := old[o.ID]; !ok || prev != o {
			j.changed[o.ID] = true
			if (o.Verify == model.VerifyTest || o.Verify == model.VerifyCommand) && !o.SandboxOK {
				j.add("PV-7: outcome %s has verify %s but sandbox_ok is false", o.ID, o.Verify)
			}
		}
	}
	for id := range old {
		if !j.outcome[id] {
			j.changed[id] = true
		}
	}
}

func (j *judge) steps(p model.PlanDiff) {
	seen, temps := map[string]bool{}, map[string]bool{}
	dropped := map[string]bool{}
	for _, s := range p.Steps {
		if s.Op == "drop" {
			dropped[s.ID] = true
		}
		if s.Op == "add" {
			temps[s.TempID] = true
		}
	}
	for i, s := range p.Steps {
		at := fmt.Sprintf("steps[%d]", i)
		switch s.Op {
		case "keep", "update", "drop":
			j.existing(at, s, seen, len(j.in.Steps) == 0)
		case "add":
			j.added(at, s, temps)
		default:
			j.add("%s: op %q is not keep, update, drop or add", at, s.Op)
			continue
		}
		if s.Op == "update" || s.Op == "add" {
			j.content(at, s, dropped, temps)
		}
		if (s.Op == "update" || s.Op == "drop") && (s.Reason == "" || utf8.RuneCountInString(s.Reason) > 200) {
			j.add("%s: reason is required and at most 200 characters", at)
		}
	}
	for _, s := range j.in.Steps { // PV-1
		if !s.Terminal() && s.Type != "integrate" && !seen[s.ID] {
			j.add("PV-1: step %s is not in the plan (keep, update or drop it)", s.ID)
		}
	}
}

// existing checks a keep, update or drop entry (PV-1, PV-6, PV-8).
func (j *judge) existing(at string, s model.PlanStep, seen map[string]bool, first bool) {
	cur, ok := j.byID[s.ID]
	switch {
	case first:
		j.add("PV-6: %s: the first plan has no steps to %s", at, s.Op)
	case !ok:
		j.add("%s: %q is not a step of this requirement", at, s.ID)
	case cur.Type == "integrate":
		j.add("%s: the integration step %s is created by foremand, not planned", at, s.ID)
	case cur.Terminal():
		j.add("PV-1: %s: step %s is %s and must not appear", at, s.ID, cur.State)
	case seen[s.ID]:
		j.add("PV-1: %s: step %s appears twice", at, s.ID)
	case s.Op == "keep":
		for _, a := range cur.Acceptance {
			if j.changed[a] {
				j.add("PV-8: %s: step %s refers to outcome %s, which spec_patch changed; update or drop it", at, s.ID, a)
				break
			}
		}
	}
	seen[s.ID] = true
}

func (j *judge) added(at string, s model.PlanStep, temps map[string]bool) {
	if !tempIDPattern.MatchString(s.TempID) {
		j.add("%s: temp_id %q must look like N1", at, s.TempID)
	}
	if !slices.Contains([]string{"build", "find_cause", "fix"}, s.Type) {
		j.add("%s: type %q must be build, find_cause or fix", at, s.Type)
	}
	if j.usedTemp[s.TempID] {
		j.add("%s: temp_id %q is used twice", at, s.TempID)
	}
	j.usedTemp[s.TempID] = true
}

// content checks the fields an update or add carries (PV-2 ids, PV-3 refs, PV-5).
func (j *judge) content(at string, s model.PlanStep, dropped, temps map[string]bool) {
	if n := utf8.RuneCountInString(s.Goal); n == 0 || n > 300 {
		j.add("%s: goal must be 1 to 300 characters, has %d", at, n)
	}
	if len(s.Acceptance) == 0 {
		j.add("%s: acceptance needs at least 1 outcome id", at)
	}
	for _, a := range s.Acceptance {
		if !j.outcome[a] {
			j.add("%s: acceptance %q is not an outcome id of the Spec", at, a)
		}
	}
	if len(s.Touches) == 0 {
		j.add("%s: touches needs at least 1 module", at)
	}
	for _, m := range s.Touches {
		if !slices.Contains(j.in.Modules, m) { // PV-5
			j.add("PV-5: %s: touches %q is not one of the modules %s", at, m, strings.Join(j.in.Modules, ", "))
		}
	}
	for _, d := range s.DependsOn { // PV-3 references
		if _, ok := j.byID[d]; !(ok && !dropped[d] && j.byID[d].State != "dropped") && !temps[d] {
			j.add("PV-3: %s: depends_on %q is neither a step that stays nor a temp_id of this plan", at, d)
		}
	}
}

// coverage is PV-2: every outcome is covered by a done step or by a step the
// plan keeps, updates or adds.
func (j *judge) coverage(p model.PlanDiff) {
	covered := map[string]bool{}
	for _, s := range j.in.Steps {
		if s.State == "done" && s.Type != "integrate" {
			for _, a := range s.Acceptance {
				covered[a] = true
			}
		}
	}
	for _, s := range p.Steps {
		acc := s.Acceptance
		if s.Op == "keep" {
			acc = j.byID[s.ID].Acceptance
		}
		if s.Op != "drop" {
			for _, a := range acc {
				covered[a] = true
			}
		}
	}
	var missing []string
	for id := range j.outcome {
		if !covered[id] {
			missing = append(missing, id)
		}
	}
	slices.Sort(missing)
	if len(missing) > 0 {
		j.add("PV-2: outcome %s is not covered by any step", strings.Join(missing, ", "))
	}
}
