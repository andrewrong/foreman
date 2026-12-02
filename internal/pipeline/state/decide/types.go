// Package decide holds the pure decision functions of the step state machine
// (spec/design/state-machine.yaml, tables A and B). Decide and DecideReq map a
// current view plus an event to an outcome; they do no I/O and execute no
// effects (TX-1: effects are returned as data for the transaction layer and
// the reconciler).
package decide

import (
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

//go:generate go run ../tablegen

// Hold values of Requirement.hold (req_hold.values). A step-table guard
// hold: set means any value except HoldNone.
const (
	HoldNone   = "none"
	HoldReplan = "replan"
	HoldRescue = "rescue"
	HoldOwner  = "owner"
	HoldParked = "parked"
	// HoldForeman waits for a foreman fix (D-138 2): no session is dispatched.
	HoldForeman = "foreman"
)

// StepView is the part of a step the step table reads. Counters holds the
// step-level counters by name; a missing counter counts as zero.
// ResumeStage is the stage recorded when the step entered waiting(hold); it
// is only read by rows whose target is queued(resume_stage).
type StepView struct {
	State       string
	Stage       string
	Type        string
	Reason      string
	ResumeStage string
	Counters    map[string]int
}

// ReqView is the part of a requirement the tables read. Hold takes the
// req_hold.values; the empty string is treated as HoldNone. "parked" is a
// hold value (the table keys on it), not a separate flag. ReqCounters holds
// the requirement-level counters by name.
type ReqView struct {
	Hold        string
	ReqCounters map[string]int
}

// Event is an event name plus the guard inputs the tables may consult. Only
// the inputs a matching row actually guards on are read; unused ones may be
// left empty.
type Event struct {
	Name     string
	Decision string // guard_enums.step_decision (table A) / req_decision (table B)
	Answer   string // guard_enums.answer
	// ForemanAnswer is guard_enums.foreman_answer: the option the owner chose
	// for the ask of a hold=foreman requirement (Transition fills it from
	// AnswerOption or Answer while the hold is foreman).
	ForemanAnswer string
	// AskKind is the kind of the answered H6 ask, AskAccess or AskGuardrail
	// (Transition fills it from the ask's options, D-170).
	AskKind    string
	Tier       string // R1|R2|R3
	SingleStep string // one|many
	Budget     string // ok|over
	Repeat     string // new|seen|held|privacy: l1_fail / check_fail whose failure signature was seen before (D-138)
	Deps       string // done|pending
	Lease      string // ok|wait

	// Payload read by the effect executors (Transition, TransitionReq). The
	// tables never read these.

	Head         string          // head sha, set:last_reviewed_sha=head
	Detail       string          // free-text trigger reason (planner/rescuer input, denial reason)
	Guidance     string          // rescuer guidance (inject_guidance)
	Resource     string          // resource of an access request (grant_access, inject_denial)
	DropReason   string          // dropped_reason, required by drop_all_steps (ACR-05)
	Subject      string          // step id the trigger concerns (owner_trigger sent directly)
	AskID        string          // owner_answer / owner_retry: which ask; empty = the only open ask
	AnswerOption string          // option id chosen (defaults to Answer)
	ResetsAt     time.Time       // quota reset time, for the waiting(quota) deadline
	Findings     []FindingIn     // add_findings
	FailingTests []string        // add_findings:check
	LogTail      string          // add_findings:check; already redacted by the caller (privguard)
	Plan         *model.PlanDiff // apply_plan_diff
	Ask          *AskContent     // create_owner_ask text; defaults are generated when nil
	Defect       *ForemanDefect  // foreman_defect, foreman_trigger and rescue_decision foreman_defect (D-138 2)
	ErrSig       string          // tick_error: signature of the handler error (D-151)
	CI           bool            // l1_pass, l1_fail: the verdict was read from a CI run of the head (D-194)
	RunEnd       *RunEnd         // the Run this event ends, written in the same transaction when the step leaves its state
}

// RunEnd is the ending of a Run (E-RUN) that rides on the event which ended it,
// so the step and its Run change together (D-151). Usage is the runs.usage JSON
// ("" for NULL), Note the runs.note ("" for NULL).
type RunEnd struct{ RunID, Outcome, Usage, Note string }

// ForemanDefect is what a session reported about a defect in what foreman
// controls (result.json foreman_defect): the reason, the evidence, and a way
// round it when it found one.
type ForemanDefect = model.ForemanDefect

// To is the resolved target of a step transition. Stage is concrete (same,
// first_stage and resume_stage are resolved). ResumeStage is set only when
// HOLD-1 rewrote a queued target.
type To struct {
	State       string
	Stage       string
	Reason      string
	ResumeStage string
}

// Outcome is the result of Decide. RowID is the step_table id; rows reached
// through the escalate pseudo-target carry "<id>+esc". Effects are the
// verbatim effect strings of the row (plus those of the escalate expansion).
// HoldRewritten reports that HOLD-1 replaced a queued target. When Ignored,
// RowID is empty and there are no effects.
//
// Causes lists the counters that were at_cap in the matched row's guards
// (expanded escalate rows included), as "<name>" without the guard kind.
// Reqs are the table B rows hit by req_hold effects, in execution order
// (Transition only).
type Outcome struct {
	RowID         string
	To            To
	Effects       []string
	Ignored       bool
	HoldRewritten bool
	Causes        []string
	Reqs          []ReqOutcome
}

// ReqOutcome is the result of DecideReq. RowID is the req_hold row id, with
// "+roo" appended for rows reached through rescue_or_owner. To is the new
// hold value.
//
// Causes is as in Outcome. Followups are table B rows run for pending
// triggers once the hold returned to none (TransitionReq only).
type ReqOutcome struct {
	RowID     string
	To        string
	Effects   []string
	Ignored   bool
	Causes    []string
	Followups []ReqOutcome
}

// Payload types carried by Event.

// FindingIn is one review finding of a reviewer result (protocol-run.yaml).
type FindingIn struct {
	Severity  string // blocking|minor
	Path      string
	Line      int
	Problem   string // <= 300 characters
	CloseWhen string // <= 200 characters
}

// AskContent is the text of an OwnerAsk. A nil Event.Ask makes the executor
// generate defaults from the H item.
type AskContent struct {
	HItem       string // H1..H7; used when the effect names none
	Category    string // A..F (D-134); empty: the fixed category of the H item
	Title       string // structured asks only (D-134)
	Situation   string
	Facts       []AskFact
	Inferred    []string
	What        string
	Changes     string
	Checked     string
	Options     []AskOption // 2..3
	Recommended string      // option id
}

// AskOption is one choice of an OwnerAsk.
type AskOption = model.AskOption

// AskFact is a sourced statement of a structured ask (D-134).
type AskFact = model.AskFact

// Row types of the generated tables.

type guard struct{ Dim, Val string }

type target struct{ State, Stage, Reason string }

type stepRow struct {
	ID, Event string
	States    []string
	Reason    string
	Types     []string
	Stages    []string
	Guard     []guard
	To        target
	Effects   []string
}

type escRow struct {
	Guard   []guard
	To      target
	Effects []string
}

type ignoreEntry struct {
	States    []string
	Reasons   []string
	Events    []string
	AllEvents bool
	Rule      string
}

type typeDef struct {
	Name          string
	Stages        []string
	RunningStages []string
	FirstStage    string
}

type waitingReason struct {
	Name   string
	Types  []string
	Stages []string
}

type holdRow struct {
	ID, Event string
	From      []string
	Guard     []guard
	To        string
	Effects   []string
}

type holdEsc struct {
	Guard   []guard
	To      string
	Effects []string
}

type holdIgnore struct{ From, Events []string }

// HoldIsSet reports whether a requirement hold value is anything but none.
func HoldIsSet(h string) bool { return holdIsSet(h) }

// FirstStageOf returns the first stage of a step type.
func FirstStageOf(typ string) string { return firstStageOf(typ) }

// StepCounterCap returns the cap of a step-level counter.
func StepCounterCap(name string) (int, bool) { l, ok := dimCounters[name]; return l, ok }

// ReqCounterCap returns the cap of a requirement-level counter.
func ReqCounterCap(name string) (int, bool) { l, ok := dimReqCounters[name]; return l, ok }

// Effects returns the effect strings of every table row (step, escalate,
// hold and rescue_or_owner expansions), with repeats.
func Effects() []string {
	var out []string
	for _, r := range stepRows {
		out = append(out, r.Effects...)
	}
	for _, r := range escRows {
		out = append(out, r.Effects...)
	}
	for _, r := range holdRows {
		out = append(out, r.Effects...)
	}
	for _, r := range holdEscRows {
		out = append(out, r.Effects...)
	}
	return out
}
