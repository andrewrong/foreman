// Package state is the single writer of step state and requirement hold
// (C-01). The pure decision core (StepView, Event, Decide, DecideReq and the
// generated transition tables of spec/design/state-machine.yaml) lives in the
// leaf package state/decide (D-099); the names below re-export it so callers
// keep using state.X. Decide and DecideReq do no I/O and execute no effects
// (TX-1: effects are returned as data for the transaction layer and the
// reconciler).
package state

import "github.com/andrewrong/foreman/internal/pipeline/state/decide"

// Hold values of Requirement.hold (req_hold.values).
const (
	HoldNone    = decide.HoldNone
	HoldReplan  = decide.HoldReplan
	HoldRescue  = decide.HoldRescue
	HoldOwner   = decide.HoldOwner
	HoldParked  = decide.HoldParked
	HoldForeman = decide.HoldForeman
)

type (
	StepView   = decide.StepView
	ReqView    = decide.ReqView
	Event      = decide.Event
	To         = decide.To
	Outcome    = decide.Outcome
	ReqOutcome = decide.ReqOutcome
	FindingIn  = decide.FindingIn
	AskContent = decide.AskContent
	AskOption  = decide.AskOption
	AskFact    = decide.AskFact
	RunEnd     = decide.RunEnd
)

// Decide and DecideReq are the pure transition functions (tables A and B).
func Decide(step StepView, req ReqView, ev Event) (Outcome, error) {
	return decide.Decide(step, req, ev)
}

func DecideReq(req ReqView, ev Event) (ReqOutcome, error) { return decide.DecideReq(req, ev) }

func holdIsSet(h string) bool { return decide.HoldIsSet(h) }

func firstStageOf(typ string) string { return decide.FirstStageOf(typ) }

// GuardrailOptions are the options of the merge guardrail ask (S47, D-170).
func GuardrailOptions() []AskOption { return decide.GuardrailOptions() }
