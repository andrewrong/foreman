package rows

import "github.com/andrewrong/foreman/internal/pipeline/lifecycle"

// Project is the per-project part of Deps (D-100 ①): everything that touches
// one repository, mirror, integration directory or sandbox policy. Workers,
// the Gate, the quota meters, the Engine and the database are shared by all
// projects, so priorities are compared across projects.
type Project struct {
	Name  string
	Slots Slots
	// Share is the weight of the project in the dispatch across projects
	// (D-211); zero or less counts as 1.
	Share     int
	Forge     Forge
	Workspace Workspace

	Code   SessionStage
	Review SessionStage
	Author SessionStage // the test plan stage of a blueprint requirement (D-247)
	// Plan, Rescue and Intake: see Deps.
	Plan   SessionStage
	Rescue SessionStage
	Intake SessionStage

	Check     CheckStage
	Integrate IntegrateStage
	Merge     MergeStage

	// Cleanup, if set, removes what a dropped requirement of this project left
	// behind (session repo, pull request, remote branch).
	Cleanup lifecycle.Cleaner

	// CodeOpen, if set, is asked before a code step of this project is
	// dispatched; false keeps the step queued (D-104: the project's default
	// branch fails its own L0, so a session's L0 failures would be the base's).
	// Review, integrate and merge are not affected.
	CodeOpen func() bool

	// Served, if set, is asked before anything of this project moves: a step
	// is dispatched, a Run reconciled (so nothing is pushed and no pull
	// request opened), a planner, rescuer or intake session started. False
	// holds all of it; Runs already started are not killed. Onboarding
	// (OB-4..OB-8, D-127) is what answers; nil means served.
	Served func() bool
}

// Open reports whether the project may be served now (Project.Served).
func (p *Project) Open() bool { return p.Served == nil || p.Served() }
