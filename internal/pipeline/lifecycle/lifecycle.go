// Package lifecycle is the database side of a requirement's life around the
// step machine: the owner-facing intake (the inbox directory, D-092; the
// Telegram conversation that turns words into a draft, D-098; the program's
// own submissions, D-105) and the planner stage (planning.go). It is all
// database work over the state package and the stores; the scheduler keeps the
// parts that need a lease, a session or a process, and calls in for the rest.
// This package imports nothing from sched.
package lifecycle

import (
	"context"
	"sync"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/bpapply"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// timeLayout is the fixed-width format internal/pipeline/state writes.
const timeLayout = bpapply.TimeLayout

// Deps is what Drafts works with; the scheduler fills it in.
type Deps struct {
	DB           *sqlite.DB // work.db
	Engine       *state.Engine
	Clock        clock.Clock
	Home         string // FOREMAN_HOME
	Constitution string // told to every intake session
	// Names lists the served projects, sorted; Resolve maps a requirement id
	// to its project name, false when that project is not served.
	Names   func() []string
	Resolve func(reqID string) (string, bool)
	// Accepting says whether a project takes new requirements (D-323: closed
	// after the admission rectification deadline); the string is the reason. nil
	// means always. Requirements already submitted are never affected.
	Accepting func(project string) (bool, string)
	// BranchHead returns the head commit of a requirement's branch; nil
	// where git is not reachable (Blueprint.Continue then fails).
	BranchHead func(ctx context.Context, reqID string) (string, error)
	// RemoteHead returns the head of the requirement's branch as the remote
	// sees it (D-318); nil where the remote cannot be asked.
	RemoteHead func(ctx context.Context, reqID string) (string, error)
	// L0Env says what the project's local check provides (D-296); nil means
	// nothing is known and no acceptance command is judged for its environment.
	L0Env func(project string) validate.LocalEnv
	// ProgramProbe resolves programs with `command -v` in the project's check
	// environment (sandbox, env and PATH of the acceptance stage, on the
	// project's main workspace) and returns those that do not resolve (D-309).
	// An error means the environment could not be asked; nil means no
	// environment is reachable here. Neither rejects a draft.
	ProgramProbe func(ctx context.Context, project string, programs []string) (missing []string, err error)
	Files        func(raw []byte, keep bool) []string // keeps (returns problems) or drops a draft's files (D-526); nil keeps none
}

// Drafts is the owner-facing intake and the inbox. Its methods are safe for
// concurrent use.
type Drafts struct {
	d         Deps
	programMu sync.Mutex // serializes SubmitProgram

	mu    sync.Mutex
	reply Replier // nil until EnableReplies
}

// draftFor judges a draft of reqID with the project's local environment (D-296).
func (dr *Drafts) draftFor(reqID string, d model.Draft) ([]string, model.Requirement, []model.Step) {
	return validate.DraftFor(d, dr.localEnv(reqID))
}

func (dr *Drafts) localEnv(reqID string) validate.LocalEnv {
	if p, ok := dr.d.Resolve(reqID); ok && dr.d.L0Env != nil {
		return dr.d.L0Env(p)
	}
	return validate.LocalEnv{}
}

// New returns Drafts over deps.
func New(d Deps) *Drafts { return &Drafts{d: d} }

// Blueprint returns the blueprint side of dr.
func (dr *Drafts) Blueprint() *bpapply.Blueprint {
	if dr == nil {
		return nil
	}
	return &bpapply.Blueprint{DB: dr.d.DB, Clock: dr.d.Clock, Head: dr.d.BranchHead, RemoteHead: dr.d.RemoteHead}
}
