package model

// RescueInput is the requirement notebook a rescuer session is told
// (protocol-run.yaml PF-CTX role_overrides.rescuer, D-112). The program
// assembles it from stored data; it holds facts only, never prose written by a
// model beyond the coder notes of ended Runs. Lists are in chronological
// (database) order; the renderer keeps the newest entries when it must cut.
type RescueInput struct {
	RunID  string
	Scope  string // step | requirement (Run.scope)
	StepID string // the step rescued; empty at requirement scope

	// Section 1: goal and constraints.
	Title, Goal    string
	Outcome        []Acceptance
	Boundaries     []string
	StepAcceptance []Acceptance // step scope: the outcomes the step must satisfy

	// Section 2: key decisions.
	Steps   []RescueStep // every step of the plan
	Rescues []RescueRunLine

	// Section 3: roads ruled out.
	Runs     []RescueRunLine     // ended coder and reviewer Runs in scope
	Findings []RescueFinding     // open blocking findings in scope
	Failure  *RescueFailure      // the latest check failure in scope
	History  []RescueFailureLine // every check failure of the requirement, oldest first (D-138 1)

	// Section 4: current state.
	Counters []RescueCounter
	Triggers []string // why this rescue was asked for, oldest first
}

// RescueStep is one step as the rescuer sees it.
type RescueStep struct{ ID, Type, Goal, State, Stage, Reason string }

// RescueRunLine is one ended Run: Role is coder, reviewer or rescuer; Note is
// runs.note (for a rescuer: its decision and guidance).
type RescueRunLine struct{ ID, StepID, Role, Model, Outcome, Note string }

// RescueFinding is one open blocking finding.
type RescueFinding struct{ ID, Location, Problem string }

// RescueFailureLine is one recorded check failure: finding id, step and its
// signature (failing check name and first failure reason).
type RescueFailureLine struct{ ID, StepID, Signature string }

// RescueFailure is the open check finding of the latest failed check.
type RescueFailure struct {
	StepID       string
	FailingTests []string
	LogTail      string
}

// RescueCounter is a counter with its cap; Scope is a step id or "requirement".
type RescueCounter struct {
	Scope, Name string
	Value, Cap  int
}
