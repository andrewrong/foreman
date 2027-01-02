// Package blueprint is the pure state machine of the single-branch blueprint
// flow (D-223 10, spec/design/state-machine.yaml section "blueprint"): one
// requirement is one branch and one coder session line. Decide does no I/O
// and executes no effect; effects are returned as data for the transaction
// layer (state.TransitionBlueprint, which is the only writer, C-01). Any
// (state, event, guard) outside the table is rejected with ErrNotApplicable:
// nothing is written, no counter is consumed.
package blueprint

import (
	"errors"
	"time"
)

// States.
const (
	Drafted       = "drafted"
	Queued        = "queued"
	Coding        = "coding"
	Checking      = "checking"
	Reviewing     = "reviewing"
	CIWait        = "ci_wait"
	Merging       = "merging"
	Waiting       = "waiting"
	HoldTurns     = "hold_turns"
	HoldCost      = "hold_cost"
	HoldReview    = "hold_review"
	HoldEnv       = "hold_env"
	HoldGuardrail = "hold_guardrail"
	HoldPrivacy   = "hold_privacy" // D-709
	HandedOff     = "handed_off"
	Done          = "done"
	Dropped       = "dropped"
	Rejected      = "rejected"
)

// Limits (state-machine.yaml blueprint.caps).
const (
	RepairCap    = 2
	TurnSegment  = 40
	TurnStep     = 100 // turns an owner_continue adds by default
	CostRaiseUSD = 5.0 // headroom one cost raise adds
)

// Cap is the cap of a plain counter (blueprint.caps); repair_rounds has
// RepairCap. An unknown counter has cap 0.
func Cap(counter string) int {
	switch counter {
	case "bad_result":
		return 2
	case "infra":
		return 4
	case "silent", "hold_reminders", "ci_extra_round", "ci_never", "mark_rounds", "suite_rechecks":
		return 1
	case "access_requests":
		return 5
	case "ci_extensions":
		return 12
	case "merge_waits":
		return 6
	case "base_red_waits":
		return 16
	case "base_moves", "env_blocks":
		return 3
	}
	return 0
}

// Counters lists the counters that have a cap.
func Counters() []string {
	return []string{"bad_result", "infra", "silent", "access_requests", "ci_extensions", "merge_waits",
		"base_moves", "env_blocks", "hold_reminders", "ci_extra_round", "ci_never", "base_red_waits"}
}

// Backoff is the wait before the n-th infra retry (1m, 5m, 15m, 30m; n is clamped).
func Backoff(n int) time.Duration {
	return []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute}[min(max(n, 1), 4)-1]
}

// ErrNotApplicable is returned for a (state, event, guard) outside the table.
var ErrNotApplicable = errors.New("blueprint: event not applicable")

// ErrInvalid is returned when the event's own input is unusable (for example a
// coder_ok whose L0 failures are not waived); the caller sends bad_result.
var ErrInvalid = errors.New("blueprint: invalid event input")

// Waiver is a coder-signed L0 waiver (D-223 2): the commands and a reason that
// names every one of them.
type Waiver struct {
	Commands []string `json:"commands"`
	Reason   string   `json:"reason"`
	Failed   []string `json:"failed,omitempty"` // the l0-check.state failures it covered, recorded at coder_ok
}

// Machine is the whole persisted state of one blueprint requirement.
type Machine struct {
	State           string             `json:"state"`
	Reason          string             `json:"reason,omitempty"`       // waiting: deps | quota | infra | access | base_red | ci_quota
	ResumeStage     string             `json:"resume_stage,omitempty"` // waiting and hold_cost: where to go back to
	NextSession     string             `json:"next_session,omitempty"` // initial | continue | repair | part
	Hold            string             `json:"hold,omitempty"`         // cost | review | env | turns | guardrail
	OpenAsk         bool               `json:"open_ask,omitempty"`
	RepairRounds    int                `json:"repair_rounds"`
	Signatures      []string           `json:"signatures,omitempty"` // failure signatures seen in repair rounds
	Counters        map[string]int     `json:"counters,omitempty"`
	Turns           int                `json:"turns"` // cumulative coder turns
	TurnCeiling     int                `json:"turn_ceiling"`
	CostByRole      map[string]float64 `json:"cost_by_role,omitempty"`
	CostCap         float64            `json:"cost_cap"`
	CostRaises      int                `json:"cost_raises,omitempty"` // D-299: owner raises plus the one automatic raise; 0 = never raised
	SessionIDs      []string           `json:"session_ids,omitempty"` // coder sessions in start order
	Plan            string             `json:"plan,omitempty"`        // "" | pending (legacy: handed off before the test_planning stage was retired, D-282) | done
	Active          string             `json:"active_session,omitempty"`
	PostHandoff     bool               `json:"post_handoff,omitempty"`
	HandoffHead     string             `json:"handoff_head,omitempty"`
	HandoffFrom     string             `json:"handoff_from,omitempty"`     // state the requirement was in when handed off (D-291)
	HandoffEvent    string             `json:"handoff_event,omitempty"`    // event that handed it off (D-713)
	HandoffConflict bool               `json:"handoff_conflict,omitempty"` // the hand-off was a real content conflict with the default branch (D-298)
	// HandoffPublished: the merge gate refused commits already on GitHub (D-741).
	HandoffPublished bool     `json:"handoff_published,omitempty"`
	HandoffClass     string   `json:"handoff_class,omitempty"`    // who the hand-off is for: foreman | requirement | owner (D-454)
	Fault            string   `json:"fault,omitempty"`            // event of a hand-off caused by foreman itself: the dev session's, not the owner's (D-368)
	InfraKey         string   `json:"infra_key,omitempty"`        // the last infra error, run-specific parts removed and hashed (D-368)
	InfraSame        int      `json:"infra_same,omitempty"`       // infra events in a row with InfraKey
	FaultRelease     string   `json:"fault_release,omitempty"`    // the release that handed off on a fault
	ResumedReleases  []string `json:"resumed_releases,omitempty"` // releases that have already resumed it once
	ResumedFault     string   `json:"resumed_fault,omitempty"`    // the fault of the last automatic resume
	ApprovedSHA      string   `json:"guardrail_approved_sha,omitempty"`
	ReviewedSHA      string   `json:"last_reviewed_sha,omitempty"`
	Waivers          []Waiver `json:"waivers,omitempty"`
	Merged           int      `json:"merged,omitempty"`
	DropReason       string   `json:"dropped_reason,omitempty"`
	Branch           string   `json:"branch,omitempty"`       // the one branch of the requirement (inv2)
	Pending          []string `json:"pending,omitempty"`      // stages a repair must still pass, in order (inv6)
	RepairKind       string   `json:"repair_kind,omitempty"`  // event that opened the current repair round (D-301)
	PartsTotal       int      `json:"parts_total,omitempty"`  // D-593: parts of a requirement bundle; 0 = an ordinary requirement
	PartIdx          int      `json:"part_idx,omitempty"`     // D-593: the part being built, from 0
	CostBase         float64  `json:"cost_base,omitempty"`    // D-593: the spend when the current part began; its cap starts there
	BaseCap          float64  `json:"base_cap,omitempty"`     // D-642: the cap the current budget started with; a higher one was raised
	OpusCap          bool     `json:"opus_cap,omitempty"`     // D-651: the current budget was widened for Opus coding
	Started          Started  `json:"started,omitzero"`       // D-651: what the last started coder session runs on
	FreshRepair      bool     `json:"fresh_repair,omitempty"` // the active session is the first of a repair round: it gets the handoff note (D-301)
}

// Started is the coder session a process was last started for, with the model
// and tier it was started on.
type Started struct {
	Session string `json:"session"`
	Model   string `json:"model"`
	Tier    string `json:"tier"`
}

// Event is one event with the facts the guards need.
type Event struct {
	Name         string
	DepsDone     bool          // dispatch: all prerequisites merged
	LeaseOK      bool          // dispatch: a session slot is available
	Signature    string        // failure events: signature of the failure (D-138 1)
	Head         string        // branch head (handoff, guardrail, owner_continue)
	Turns        int           // max_turns: turns the segment used
	Amount       float64       // owner_raise_cost: the new cap in USD
	TurnGrant    int           // owner_continue from hold_turns: extra turns (0 = 100)
	SessionID    string        // dispatch: id of the session to start (initial, repair round 2)
	Reason       string        // owner_drop: dropped_reason
	Waiver       *Waiver       // coder_ok
	L0Failed     []string      // coder_ok: failing L0 commands in l0-check.state
	ResetsIn     time.Duration // waiting(quota): time to the quota reset
	Branch       string        // draft_valid: the requirement's branch
	BaseRed      bool          // ci_fail: every failing check is also red on the default branch (D-449)
	CIQuota      bool          // ci_fail: GitHub started no failing job, the Actions quota is used up (D-684)
	Mechanical   bool          // check_fail: the finding carries an exact instruction the coder can follow (D-454 4)
	FailingTests []string      // check_fail, ci_fail: the failed gates or tests, written to the findings (D-242)
	LogTail      string        // check_fail, ci_fail: what the gate reported, written to the findings (D-242)
	Findings     []Finding     // review_changes: the reviewer's items, written to the findings (D-244)
	Published    bool          // needs_action: the merge gate refused commits already on GitHub (D-741)
	Conflict     bool          // check_fail, merge_conflict, merge_back_conflict: a real content conflict with the default branch (D-298)
	Detail       string        // failure output or the coder's env_blocked note; told to the owner as it came, read by Decide only to tell whether two infra errors are the same one (D-368)
	Release      string        // the foreman release applying the event (D-368)
	EstLines     int           // draft_valid and a part switch: the estimate of the work that starts (D-642)
	Parts        int           // draft_valid: the number of parts of a requirement bundle (D-593), 0 for an ordinary one
	SharedWith   string        // check_fail: another requirement whose open hand-off carries the same signature (D-382)
}

// Outcome is the result of one applied event.
type Outcome struct {
	RowID    string
	From, To string
	Machine  Machine
	Effects  []string      // the row's effects, verbatim, plus "resume:<stage>" when a wait or hold ends
	Mode     string        // dispatch into coding: initial | continue | repair
	Segment  int           // dispatch into coding: turns this session may use
	Session  string        // dispatch into coding: the session id to run
	Deadline time.Duration // wait bound of the new state; 0 = bounded by other rows (see BoundOf)
}

// Finding is one item of a review_changes event (D-244).
type Finding struct {
	Severity  string // blocking | minor
	Path      string
	Line      int
	Problem   string
	CloseWhen string
}
