package model

import "time"

// Event names a stage returns to its caller (state-machine.yaml step_table
// events produced by the reconciler).
const (
	EventRunOK            = "run_ok"
	EventCheckPass        = "check_pass"
	EventCheckFail        = "check_fail"
	EventReviewApprove    = "review_approve"
	EventReviewChanges    = "review_changes"
	EventMergeBackConfl   = "merge_back_conflict"
	EventL1Pass           = "l1_pass"
	EventL1Fail           = "l1_fail"
	EventCIProgress       = "ci_progress"
	EventLeaseWait        = "lease_wait"
	EventMerged           = "merged"
	EventMergeConflict    = "merge_conflict"
	EventSpecConflict     = "spec_conflict"
	EventCoderEnvBlocked  = "coder_env_blocked" // a coder Run reported status env_blocked: the environment, not the code, failed (blueprint B23)
	EventForemanDefect    = "foreman_defect"    // a coder or reviewer Run declared a foreman defect (Event.Defect, D-138 2)
	EventSessionSilent    = "session_silent"    // a code or review session left no new event for the silence limit and was ended (D-141 2)
	EventInfra            = "infra"
	EventBadResult        = "bad_result"
	EventMarkAsk          = "mark_needs_owner"   // check: only the owner can let marked lines through (D-709); Detail is the question
	EventOwnerMarkOK      = "owner_mark_ok"      // the owner let them through
	EventOwnerMarkReal    = "owner_mark_real"    // the owner says they are real
	EventOwnerMarkRevoked = "owner_mark_revoked" // the same after he let them through (D-720)
	EventOwnerMarkReask   = "owner_mark_reask"   // the question may not have listed everything (D-720)
	EventGuardrailHit     = "guardrail_hit"      // merge: the diff touches a guardrail path (S47)
	EventSuiteUnproven    = "suite_unproven"     // merge: CI no longer proves a suite it was left (D-732)
	EventNeedsRereview    = "needs_rereview"     // merge: base changed files of the PR after update-branch (S46)
	EventDeadlinePassed   = "deadline_passed"    // waiting(ci): no run found, or queued without a runner (S33)
	EventPlannerOK        = "planner_ok"         // a planner Run left a valid plan (Event.Plan)
	EventPlannerFailed    = "planner_failed"     // table B: the plan is missing, unreadable or invalid
	EventIntakeOK         = "intake_ok"          // an intake Run left a readable draft.json and reply.md (Event.Intake)
	EventTickError        = "tick_error"         // a handler error that is probably transient (S91-S96, D-151); Detail is the error text
	EventNeedsAction      = "needs_action"       // a handler error only a person can fix (S97, S98, D-151); Detail is the Chinese reason
	EventTickOK           = "tick_ok"            // a handler call without error: clears the repeat count (implicit write, D-151)
	EventStepResume       = "step_resume"        // foreman resume on a waiting(infra) step (S99, D-151)
)

// MarkAskPrefix starts the Detail of a mark_needs_owner event.
const MarkAskPrefix = "allow-mark: "

// MarkTooManyPrefix is MarkAskPrefix for a question too long to show in full:
// it offers no approval.
const MarkTooManyPrefix = "allow-mark-too-many: "

// Event is the value a stage returns after it acted (MD-7: stage packages
// never import internal/pipeline; the scheduler converts the value into a
// state.Event and calls state.Transition). Only the fields the named event
// needs are set.
type Event struct {
	Name            string
	Head            string   // head sha the event refers to (set:last_reviewed_sha=head)
	Merged          string   // check_pass of a fix step the check merged back (S41f, D-162): the merge-back commit
	Detail          string   // free text: why (bad_result, infra, merge conflict files)
	Deterministic   bool     // tick_error: the error will repeat identically; counted across Runs (D-193)
	Note            string   // coder result note, stored as runs.note (D-111)
	PR              int      // pull request number (l1_pass, merged)
	Files           []string // merged: the paths the merged pull request changed (D-331)
	FailingTests    []string
	Conflict        bool     // a real content conflict with the default branch or the requirement branch (D-298)
	FailedChecks    []string // l1_fail: names of the failed check runs (D-192)
	FailedWorkflows []string // l1_fail: workflow file base name of each FailedChecks entry, "" when unknown (D-319)
	BaseRed         bool     // l1_fail: every failed check run also failed on the default branch (D-449)
	CIQuota         bool     // l1_fail: GitHub started none of the failed jobs, the Actions quota is used up (D-684)
	Mechanical      bool     // check_fail: the finding names the exact fix (vacuous selector); a repeated signature is not an early stop (D-454 4)
	LogTail         string   // check_fail / l1_fail; the stage already cut it to <= 80 lines
	Findings        []Finding
	Plan            *PlanDiff      // planner_ok
	Intake          *IntakeOut     // intake_ok
	Defect          *ForemanDefect // foreman_defect (D-138 2)
	Usage           Usage
	CI              *CITiming // l1_pass, l1_fail: when the CI of the head was queued, started and ended (D-186)
}

// CITiming is read from the workflow runs of a head.
type CITiming struct{ Created, Started, Ended time.Time }

// Finding is one review finding carried by review_changes (PF-RESULT).
type Finding struct {
	Severity  string // blocking|minor
	Path      string
	Line      int
	Problem   string
	CloseWhen string
}

// Usage is the usage of the Run behind an event, as the model reported it
// (D-091). Known is false when the stream had no result event: the usage is
// then unknown, which is not the same as zero, and runs.usage stays NULL.
type Usage struct {
	Known                                bool
	Input, Output, CacheRead, CacheWrite int64
	Turns                                int
	CostUSD                              float64
	// A reviewer Run only (D-162): the size of the diff in its review packet
	// and whether it was cut to the limit.
	DiffBytes int
	DiffCut   bool
	// Models is the model ids the result event's modelUsage named (what really
	// ran, D-586), sorted and comma-joined; empty when none was named.
	Models string
	// CPUMS is the CPU of the model session's process tree (D-641); 0 when
	// unknown. Not part of the stored usage, and known without a result event.
	CPUMS int64
}

// PublishedRefusalPrefix opens the needs_action reason of a merge gate that
// refused commits already on GitHub: no coder can fix those (D-741).
const PublishedRefusalPrefix = "已推送的提交没有通过隐私门禁，未合并"
