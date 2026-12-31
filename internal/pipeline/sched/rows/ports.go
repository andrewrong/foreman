package rows

import (
	"context"
	"time"

	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// The interfaces below (re-exported by package sched, portsalias.go) are
// everything the scheduler asks of stages, the workspace and the forge
// (D-078, MD-12). The composition root (internal/app)
// implements them over the stage, workspace, forge, harness and sandbox
// packages and injects them; this package imports none of those. Stages hand
// back event values (model.Event) and the scheduler alone calls
// state.Transition (MD-7, C-01).

// Roles of the Runs of session stages.
const (
	RoleCoder    = "coder"
	RoleReviewer = "reviewer"
)

// Call names who a forge operation or a Gate lease is made for.
type Call struct {
	Priority gate.Priority
	Caller   gate.Caller
}

// Slots are the Gate resource names a dispatch demands that belong to other
// modules: the forge's REST and write budgets and the repository's merge
// slot. The composition root fills them from the packages that own them; the
// merge slot key must be the one forge ingests base health under (RES-SLOTS,
// RES-BASE).
type Slots struct {
	REST, Write, Merge string
}

// Forge is what the scheduler needs from the forge.
type Forge interface {
	// EnsureFresh refreshes the rate-limit readings when stale (FG-2).
	EnsureFresh(ctx context.Context) error
	// RefreshBase polls the repository once so the base-health reading the
	// merge lease depends on is fresh.
	RefreshBase(ctx context.Context, call Call)
}

// Workspace is what the scheduler needs from the repositories.
type Workspace interface {
	// CreateSessionRepo creates the requirement's session repository in dir
	// from the mirror (D-045) and returns its path.
	CreateSessionRepo(ctx context.Context, reqID, dir string) (string, error)
	// Diff returns the diff of a step; unreadable means empty.
	Diff(ctx context.Context, d DiffSpec) string
}

// Packeter is the optional Workspace extension that builds a ReviewPacket (D-155).
type Packeter interface {
	Packet(ctx context.Context, d DiffSpec) ReviewPacket
}

// Adopter is the optional Workspace extension that brings the requirement
// branch, and the coder's session repo with it, to the tip on GitHub before a
// coder round (D-333): update-branch or a person may have added commits there.
type Adopter interface {
	AdoptRemote(ctx context.Context, reqID, sessionRepo, branch string) error
}

// BaseSyncer is the optional Workspace extension that brings the default branch
// into the coder's session repo before a coder round (D-413): a prerequisite may
// have merged while the requirement was held.
type BaseSyncer interface {
	SyncBase(ctx context.Context, reqID, sessionRepo, branch string) error
}

// Proc is a session process the scheduler started and waits for.
type Proc interface {
	Done() <-chan struct{}
}

// MergeBack is the squash merge a reviewer's approval of a build or fix step
// performs (nil for integrate steps).
type MergeBack struct {
	ReqID, StepID, SessionRepo, SessionBranch, Subject string
}

// SessionJob is one Run of a session stage (code, review).
type SessionJob struct {
	RunID, StepID, Role, Model, RunDir, SessionRepo string
	Effort                                          string // overrides the role's configured effort (D-651)
	Acceptance                                      []string
	Brief                                           Brief
	Lease                                           *gate.Lease
	MergeBack                                       *MergeBack
	Plan                                            *model.PlanInput   // planner Runs only; StepID, Brief and Acceptance are empty then
	Intake                                          *model.IntakeInput // intake Runs only; likewise
}

// SessionStage is a stage that runs a model session in the background.
type SessionStage interface {
	// Timeout is how long a session may run.
	Timeout() time.Duration
	// Start prepares the Run and launches the session. beforeLaunch is called
	// after the preparation and before the process is forked (the scheduler
	// takes launch.lock there); an error from it is returned unchanged.
	Start(ctx context.Context, job SessionJob, beforeLaunch func() error) (Proc, error)
	// Collect reads what the session left and returns the event of the Run.
	// exited is the process this scheduler started, nil when unknown (after a
	// restart); timedOut says it was killed for running too long.
	Collect(ctx context.Context, job SessionJob, exited Proc, timedOut bool) (model.Event, error)
}

// CheckJob is one L0 run.
type CheckJob struct {
	RunID, StepID, SessionRepo, SessionBranch, RunDir string
	// MergeBack: merge the step back once L0 passes, no review of its own (S41f, D-162).
	MergeBack *MergeBack
	// Acceptance are the verify=test|command items the check stage executes after L0 (D-238).
	Acceptance []AccCmd
	// CIItems are the verify=ci items: deferred to CI, never run by the check (D-296).
	CIItems []CIItem
}

// AccCmd is one executable acceptance item: its id and the shell command.
type AccCmd struct{ ID, Command string }

// CheckStage runs L0 on the head of a step.
type CheckStage interface {
	Run(ctx context.Context, job CheckJob) (model.Event, error)
}

// IntegrateJob is one attempt of the integrate stage (push, pull request, L1).
type IntegrateJob struct {
	ReqID, Title, Body string
	PR                 int
	Call               Call
	DeadlinePassed     bool
	CIJobs             []string       // CI jobs of verify=ci items: each must succeed on the head (D-296)
	Reruns             map[string]int // E-PR.l1_reruns: head sha -> count
	// RerunAt (head sha -> when its rerun was requested), ReworkedAt (start of
	// the latest check run) and Now let L1 tell an old failure apart (D-646).
	RerunAt         map[string]time.Time
	ReworkedAt, Now time.Time
	MarkRerun       func(ctx context.Context, head string) error
	// PushedHead is the head of the last successful push; the stage pushes
	// only when the branch head differs (D-119 2). PollDue is the throttle's
	// answer: without it the stage makes no GitHub request (D-119 1).
	PushedHead string
	PollDue    bool
	// SessionRepo is the requirement's session repo (D-154): a conflict with
	// the default branch puts the base ref there.
	SessionRepo string
	// Coverage are the acceptance items of a blueprint requirement: the PR body
	// gets the table of their tests (D-282).
	Coverage []AccText
}

// AccText is one acceptance item as the PR body table shows it.
type AccText struct{ ID, Text string }

// IntegrateResult is what the integrate stage learned; Event is nil when
// there is nothing to report yet.
type IntegrateResult struct {
	PR     int
	Head   string
	Event  *model.Event
	Pushed bool // the branch was pushed (Head is what was pushed)
	Polled bool // GitHub was polled
}

// IntegrateStage pushes the requirement branch, finds or opens the pull
// request and reads L1 once.
type IntegrateStage interface {
	Run(ctx context.Context, job IntegrateJob) (IntegrateResult, error)
}

// MergeJob is one attempt of the merge stage.
type MergeJob struct {
	ReqID                           string
	PR                              int
	Head                            string
	Call                            Call
	LastReviewed, GuardrailApproved string
	Reruns                          map[string]int
	MarkRerun                       func(ctx context.Context, head string) error
	DeadlinePassed                  bool
	CIJobs                          []string // D-296, as IntegrateJob.CIJobs
	// Claim is asked right before the merge request; false sends none (D-720).
	Claim func(ctx context.Context) (bool, error)
}

// MergeResult is what the merge stage learned; Head is the pull request head
// GitHub reported, which moves under update-branch.
type MergeResult struct {
	Head  string
	Event *model.Event
	// Warnings are failures that do not stop the requirement (the remote
	// branch could not be deleted, D-094); the scheduler logs them.
	Warnings []string
	Open     bool // the pull request was seen open before anything was sent (D-720)
}

// MergeStage brings the pull request up to date and merges it.
type MergeStage interface {
	Run(ctx context.Context, job MergeJob) (MergeResult, error)
}
