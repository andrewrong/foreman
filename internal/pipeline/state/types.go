// Package state is the single writer of step state and requirement hold
// (C-01). The blueprint machine's pure decision core lives in state/blueprint
// and its persistence in state/blueprint/fx; this package keeps the creation
// entry points of requirements, steps and intake Runs, the owner notice and
// priority writers, and the names of the leaf package state/decide that
// callers use as state.X (D-099).
package state

import "github.com/andrewrong/foreman/internal/pipeline/state/decide"

// Hold values of Requirement.hold. The blueprint tables still raise
// req_hold:owner:* (a hold of the owner), so the values stay.
const (
	HoldNone    = "none"
	HoldReplan  = "replan"
	HoldRescue  = "rescue"
	HoldOwner   = "owner"
	HoldParked  = "parked"
	HoldForeman = "foreman"
)

type (
	AskContent = decide.AskContent
	AskOption  = decide.AskOption
	AskFact    = decide.AskFact
)

// Event names a transition of a step; OnTransition reports it to observers.
type Event struct{ Name string }

// To is the target state of a transition.
type To struct{ State, Stage, Reason string }

// Outcome is what OnTransition reports of a transition: the table row that
// matched and the state it led to.
type Outcome struct {
	RowID string
	To    To
}

// firstStageOf is the first stage of a step type: integrate steps start at
// check, every other type at code.
func firstStageOf(typ string) string {
	if typ == "integrate" {
		return "check"
	}
	return "code"
}
