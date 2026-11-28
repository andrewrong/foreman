package model

// PlanDiff is a plan.json of a planner Run (spec/design/protocol-plan.yaml).
// The json tags are the file's field names. role/planner validates it and
// hands it to the scheduler in Event.Plan; state.Transition applies it in one
// transaction (apply_plan_diff), re-checking the rules that need the current
// database (PV-1, PV-3, PV-9) and the base version.
type PlanDiff struct {
	SchemaVersion   int        `json:"schema_version"`
	RunID           string     `json:"run_id"` // the planner Run, to find its snapshot (PV-9)
	BaseSpecVersion int        `json:"base_spec_version"`
	SpecPatch       *SpecPatch `json:"spec_patch,omitempty"`
	Steps           []PlanStep `json:"steps"`
}

// SpecPatch holds the Spec fields a plan may change; nil means unchanged.
type SpecPatch struct {
	Change     *[]string     `json:"change,omitempty"`
	Outcome    *[]Acceptance `json:"outcome,omitempty"`
	Boundaries *[]string     `json:"boundaries,omitempty"`
	Unknowns   *[]Unknown    `json:"unknowns,omitempty"`
	Hints      *[]string     `json:"hints,omitempty"`
}

// PlanStep is one entry of plan.json steps.
type PlanStep struct {
	Op         string   `json:"op"` // keep|update|drop|add
	ID         string   `json:"id,omitempty"`
	TempID     string   `json:"temp_id,omitempty"` // N<n>, op add
	Type       string   `json:"type,omitempty"`    // build|find_cause|fix, op add
	Goal       string   `json:"goal,omitempty"`
	Acceptance []string `json:"acceptance,omitempty"`
	DependsOn  []string `json:"depends_on,omitempty"` // step ids or temp ids
	Touches    []string `json:"touches,omitempty"`
	Reason     string   `json:"reason,omitempty"`
}

// PlanInput is everything a planner session is told (protocol-plan.yaml
// input_to_planner). The scheduler gathers it from the database; the context
// renderer and the plan validator read nothing else.
type PlanInput struct {
	RunID        string
	Constitution string
	Spec         Spec
	SpecVersion  int
	Steps        []PlanStepInfo
	Triggers     []string // why a plan is wanted, oldest first
	Modules      []string // the values touches may take (PV-5)
}

// PlanStepInfo is the current state of one step as the planner sees it.
type PlanStepInfo struct {
	ID, Type, Goal, State string
	Acceptance            []string
	DependsOn             []string
	Touches               []string
	Merged                bool // the step's commit is merged back into the requirement branch
}

// Terminal reports whether the step is done or dropped.
func (s PlanStepInfo) Terminal() bool { return s.State == "done" || s.State == "dropped" }
