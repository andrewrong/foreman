package decide

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// PlanView is the part of a step the plan checks read.
type PlanView struct{ ID, Type, State string }

// PlanOps is the classified content of a plan diff.
type PlanOps struct {
	Drops   map[string]string // id -> reason
	Updates []model.PlanStep
	Adds    []model.PlanStep
}

// ClassifyPlan checks PV-1 (every non-terminal, non-integrate step of the
// basis exactly once) and sorts the ops into drops, updates and adds.
func ClassifyPlan(p *model.PlanDiff, byID map[string]*PlanView, basis map[string]bool, steps []PlanView) (*PlanOps, error) {
	seen := map[string]bool{}
	ops := &PlanOps{Drops: map[string]string{}}
	for i, ps := range p.Steps {
		switch ps.Op {
		case "keep", "update", "drop":
			s := byID[ps.ID]
			if err := checkPlanStepRef(i, ps, s, seen, basis); err != nil {
				return nil, err
			}
			if s.State == "done" { // finished since the snapshot: keep/update mean keep, drop is invalid (PV-9)
				continue
			}
			if ps.Op == "drop" {
				ops.Drops[ps.ID] = ps.Reason
			}
			if ps.Op == "update" {
				ops.Updates = append(ops.Updates, ps)
			}
		case "add":
			ops.Adds = append(ops.Adds, ps)
		default:
			return nil, fmt.Errorf("plan step %d: op %q", i, ps.Op)
		}
	}
	for id := range basis {
		if byID[id] != nil && byID[id].Type != "integrate" && !seen[id] {
			return nil, fmt.Errorf("apply_plan_diff: step %s missing from the plan (PV-1)", id)
		}
	}
	// Non-done integrate steps are dropped; DT-2 recreates them.
	for _, s := range steps {
		if s.Type == "integrate" && s.State != "done" && s.State != "dropped" {
			ops.Drops[s.ID] = "integrate step recreated by DT-2 after replan"
		}
	}
	return ops, nil
}

// checkPlanStepRef validates a keep/update/drop op against the step it names.
func checkPlanStepRef(i int, ps model.PlanStep, s *PlanView, seen, basis map[string]bool) error {
	if s == nil {
		return fmt.Errorf("plan step %d: unknown step %q", i, ps.ID)
	}
	if seen[ps.ID] {
		return fmt.Errorf("plan step %d: %s appears twice (PV-1)", i, ps.ID)
	}
	seen[ps.ID] = true
	if s.Type == "integrate" {
		return fmt.Errorf("plan step %d: integrate step %s is not planned (DT-2)", i, ps.ID)
	}
	if s.State == "dropped" || (s.State == "done" && !basis[s.ID]) {
		return fmt.Errorf("plan step %d: %s is terminal (PV-1)", i, ps.ID)
	}
	return nil
}

// ResolvePlanDeps assigns new ids (<reqID>/S<n>), resolves dependencies and runs
// the acyclicity check (PV-3). dependsOf reads the current dependencies of a
// step. It returns the temp-id map and the new deps.
func ResolvePlanDeps(ops *PlanOps, byID map[string]*PlanView, steps []PlanView, maxSeq int, reqID string, dependsOf func(id string) []string) (map[string]string, map[string][]string, error) {
	temp := map[string]string{}
	for _, ps := range ops.Adds {
		if ps.TempID == "" || temp[ps.TempID] != "" {
			return nil, nil, fmt.Errorf("add step: temp_id %q missing or duplicated", ps.TempID)
		}
		maxSeq++
		temp[ps.TempID] = fmt.Sprintf("%s/S%d", reqID, maxSeq)
	}
	deps := map[string][]string{} // all steps that stay
	for _, s := range steps {
		if _, dropped := ops.Drops[s.ID]; !dropped && s.State != "dropped" {
			deps[s.ID] = dependsOf(s.ID)
		}
	}
	resolve := func(refs []string) ([]string, error) {
		out := []string{}
		for _, r := range refs {
			if id, ok := temp[r]; ok {
				r = id
			} else if _, dropping := ops.Drops[r]; byID[r] == nil || byID[r].State == "dropped" || dropping {
				return nil, fmt.Errorf("depends_on %q does not exist or is dropped (PV-3)", r)
			}
			out = append(out, r)
		}
		return out, nil
	}
	newDeps := map[string][]string{}
	for _, ps := range ops.Updates {
		d, err := resolve(ps.DependsOn)
		if err != nil {
			return nil, nil, err
		}
		newDeps[ps.ID], deps[ps.ID] = d, d
	}
	for _, ps := range ops.Adds {
		d, err := resolve(ps.DependsOn)
		if err != nil {
			return nil, nil, err
		}
		newDeps[temp[ps.TempID]], deps[temp[ps.TempID]] = d, d
	}
	if cyc := findCycle(deps); cyc != nil {
		return nil, nil, fmt.Errorf("apply_plan_diff: dependency cycle %s (PV-3)", strings.Join(cyc, " -> "))
	}
	return temp, newDeps, nil
}

// PlanMaxSeq is the sequence number of a step id (<req>/S<n>).
func PlanMaxSeq(id string) int {
	_, n, _ := strings.Cut(id, "/S")
	var v int
	fmt.Sscanf(n, "%d", &v)
	return v
}

// CheckPlanFields validates the fields of an update or add op.
func CheckPlanFields(ps model.PlanStep) error {
	if ps.Goal == "" || utf8.RuneCountInString(ps.Goal) > 300 {
		return fmt.Errorf("step goal must be 1..300 characters")
	}
	if len(ps.Acceptance) == 0 || len(ps.Touches) == 0 {
		return fmt.Errorf("step %s: acceptance and touches need at least 1 item", cmp.Or(ps.ID, ps.TempID))
	}
	return nil
}

// findCycle returns one cycle of the graph as a node path, or nil.
func findCycle(g map[string][]string) []string {
	const (
		white = iota
		grey
		black
	)
	color := map[string]int{}
	var stack, cycle []string
	var visit func(n string) bool
	visit = func(n string) bool {
		color[n] = grey
		stack = append(stack, n)
		for _, m := range g[n] {
			switch color[m] {
			case grey:
				i := slices.Index(stack, m)
				cycle = append(slices.Clone(stack[i:]), m)
				return true
			case white:
				if _, ok := g[m]; ok && visit(m) {
					return true
				}
			}
		}
		stack = stack[:len(stack)-1]
		color[n] = black
		return false
	}
	keys := make([]string, 0, len(g))
	for k := range g {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if color[k] == white && visit(k) {
			return cycle
		}
	}
	return nil
}

// ApplySpecPatch overwrites the parts of sp the patch carries.
func ApplySpecPatch(sp *model.Spec, p *model.SpecPatch) {
	if p.Change != nil {
		sp.Change = *p.Change
	}
	if p.Outcome != nil {
		sp.Outcome = *p.Outcome
	}
	if p.Boundaries != nil {
		sp.Boundaries = *p.Boundaries
	}
	if p.Unknowns != nil {
		sp.Unknowns = *p.Unknowns
	}
	if p.Hints != nil {
		sp.Hints = *p.Hints
	}
}
