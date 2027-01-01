package rows

import (
	"context"

	"github.com/andrewrong/foreman/internal/pipeline/bpapply"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

// LocalEnv is what a project's L0 provides (D-296).
type LocalEnv = validate.LocalEnv

// Project is the per-project part of Deps (D-100 ①): everything that touches
// one repository, mirror, integration directory or sandbox policy. Workers,
// the Gate, the quota meters, the Engine and the database are shared by all
// projects, so priorities are compared across projects.
type Project struct {
	Name string
	// LocalEnv is what the project's L0 provides, against which acceptance
	// commands are judged at submission (D-296).
	LocalEnv validate.LocalEnv
	// ProgramProbe, if set, resolves programs in the project's check
	// environment (D-309); nil means it cannot be asked here.
	ProgramProbe func(ctx context.Context, programs []string) (missing []string, err error)
	Slots        Slots
	// Share is the weight of the project in the dispatch across projects
	// (D-211); zero or less counts as 1.
	Share     int
	Forge     Forge
	Workspace Workspace

	Code   SessionStage
	Review SessionStage
	// Intake: see Deps.
	Intake SessionStage

	Check     CheckStage
	Integrate IntegrateStage
	Merge     MergeStage

	// Cleanup, if set, removes what a dropped requirement of this project left
	// behind (session repo, pull request, remote branch).
	Cleanup bpapply.Cleaner

	// CodeOpen, if set, is asked before a code step of this project is
	// dispatched; false keeps the step queued (D-104: the project's default
	// branch fails its own L0, so a session's L0 failures would be the base's).
	// Review, integrate and merge are not affected.
	CodeOpen func() bool

	// Served, if set, is asked before anything of this project moves: a step
	// is dispatched, a Run reconciled (so nothing is pushed and no pull
	// request opened), a planner or intake session started. False
	// holds all of it; Runs already started are not killed. Onboarding
	// (OB-4..OB-8, D-127) is what answers; nil means served.
	Served func() bool
	// Unserved, if set, says in Chinese why Served or Held keeps the project
	// from starting work, "" when neither does (D-729).
	Unserved func() string

	// Held, if set, is asked before a requirement of this project is stepped;
	// true leaves it where it is, counting no fault (D-708: the privacy gate's
	// word lists cannot be used, so checking, CI wait and merging would fail).
	Held func() bool
}

// Open reports whether the project may be served now (Project.Served).
func (p *Project) Open() bool { return p.Served == nil || p.Served() }
