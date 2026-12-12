package sched

import "github.com/andrewrong/foreman/internal/pipeline/sched/rows"

// The scheduler's ports live in package rows (ports.go); these aliases keep them
// addressable as sched.X for the composition root and the tests.
type (
	Call            = rows.Call
	Slots           = rows.Slots
	Forge           = rows.Forge
	Workspace       = rows.Workspace
	Packeter        = rows.Packeter
	Adopter         = rows.Adopter
	BaseSyncer      = rows.BaseSyncer
	Proc            = rows.Proc
	MergeBack       = rows.MergeBack
	SessionJob      = rows.SessionJob
	SessionStage    = rows.SessionStage
	CheckJob        = rows.CheckJob
	AccCmd          = rows.AccCmd
	CIItem          = rows.CIItem
	LocalEnv        = rows.LocalEnv
	CheckStage      = rows.CheckStage
	IntegrateJob    = rows.IntegrateJob
	IntegrateResult = rows.IntegrateResult
	IntegrateStage  = rows.IntegrateStage
	MergeJob        = rows.MergeJob
	MergeResult     = rows.MergeResult
	MergeStage      = rows.MergeStage
	Project         = rows.Project
	RunWatch        = rows.RunWatch
	RunFailure      = rows.RunFailure
)

// Roles of the Runs of session stages.
const (
	RoleCoder    = rows.RoleCoder
	RoleReviewer = rows.RoleReviewer

	// SilentNotePrefix: see rows.SilentNotePrefix.
	SilentNotePrefix = rows.SilentNotePrefix
)
