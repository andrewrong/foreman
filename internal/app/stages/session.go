package stages

// The session stage: the sched.SessionStage of the coder and reviewer
// sessions (Start, Collect), the brief that becomes context.md and the two
// finishers. The session's own environment lives in sessionbin.go and
// prodsock.go.

import (
	"context"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/spec/model"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	stagecode "github.com/andrewrong/foreman/internal/stage/code"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
	stagereview "github.com/andrewrong/foreman/internal/stage/review"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/session"
	"github.com/andrewrong/foreman/prompts"
)

// briefInput converts the scheduler's Brief to the input of context.md.
func briefInput(b sched.Brief) ctxmd.Input {
	in := ctxmd.Input{Role: b.Role, Constitution: b.Constitution, Goal: b.Goal, Boundaries: b.Boundaries,
		Change: b.Change, StepID: b.StepID, StepGoal: b.StepGoal, Diff: b.Diff, Stat: b.Stat, Truncated: b.Truncated, Range: b.Range, Uncovered: b.Uncovered, Guarded: b.Guarded, RedGreenWarning: b.RedGreenWarning, Checks: b.Checks, Guidance: b.Guidance, Hint: b.Hint}
	for _, o := range b.Omitted {
		in.Omitted = append(in.Omitted, ctxmd.Omitted(o))
	}
	for _, a := range b.Outcome {
		in.Outcome = append(in.Outcome, ctxmd.Acc(a))
	}
	for _, a := range b.StepAcceptance {
		in.StepAcceptance = append(in.StepAcceptance, ctxmd.StepAcc(a))
	}
	for _, o := range b.Others {
		in.Others = append(in.Others, ctxmd.StepLine(o))
	}
	for _, f := range b.OpenFindings {
		in.OpenFindings = append(in.OpenFindings, ctxmd.FindingLine(f))
	}
	for _, p := range b.Prereqs {
		in.Prereqs = append(in.Prereqs, ctxmd.Prereq(p))
	}
	for _, a := range b.Attempts {
		in.Attempts = append(in.Attempts, ctxmd.Attempt(a))
	}
	in.Assumptions = b.Assumptions
	for _, i := range b.Inputs {
		in.Inputs = append(in.Inputs, ctxmd.InputRef{Name: i.Name, Kind: i.Kind, Source: i.Source, CapturedAt: i.CapturedAt, Sample: i.Sample, Unavailable: i.Unavailable})
	}
	for _, d := range b.Design {
		in.Design = append(in.Design, ctxmd.DesignRef{Name: d.Name, Note: d.Note, Src: d.Req})
	}
	if b.Bug != nil {
		bug := ctxmd.Bug(*b.Bug)
		in.Bug = &bug
	}
	if b.Handoff != nil {
		in.Handoff = &ctxmd.Handoff{Kind: b.Handoff.Kind, Round: b.Handoff.Round, Stat: b.Handoff.Stat, Range: b.Handoff.Range}
	}
	if b.LastFailure != nil {
		in.LastFailure = &ctxmd.Failure{FailingTests: b.LastFailure.FailingTests, LogTail: modernConflictTail(b.LastFailure.LogTail), Repeats: b.LastFailure.Repeats}
	}
	return in
}

// Session is sched.SessionStage of the code and review stages.
type Session struct {
	Prompt string
	// Integ, when set, gives a coder session the default branch tip as
	// integrate.DefaultRef before it starts (the ref a conflict brief names).
	Integ     *integrate.Dir
	Launcher  launch.Launcher
	Toolchain launch.ToolchainSource
	// BaseToolchain resolves the toolchain of the default branch under scratch
	// (a directory it removes again); a coder Run starts on it when the step's
	// own mise config does not resolve (D-183). nil: no fallback.
	BaseToolchain  func(ctx context.Context, scratch string) (launch.Toolchain, error)
	Policy         policy.Inputs
	Exe            string // foreman binary serving launch.FlagRunSession; empty: os.Args[0]
	NewAdapter     func(role api.Role, lease *gate.Lease) (api.Adapter, error)
	SessionTimeout time.Duration // 0: ctxmd.DefaultTimeout
	Limits         launch.Limits // nice and CPU watchdog of the session tree (D-443)
	MaxTurns       int           // 0: ctxmd.DefaultMaxTurns
	RunExtra       func(role api.Role, stepID string) map[string]string
	// onLaunch, if set, sees the outcome of every session process start; the
	// daemon's /health reads it (D-140).
	OnLaunch func(error)
	// contextOf renders context.md; nil means the step context of ctxmd.Render.
	ContextOf func(job sched.SessionJob) string
	// rules returns the language rules to put into context.md (D-020); nil: none.
	Rules  func(job sched.SessionJob) []string
	Finish func(ctx context.Context, env ctxmd.Env, job sched.SessionJob, req ctxmd.Request, res ctxmd.Result) (model.Event, error)
	// L0, when set, gives coder sessions the L0 script (D-221, D-222); Repo, BaseRef and RunDir are filled per Run.
	L0 *stagecheck.ScriptRequest
	// ContextFiles are the repo-relative files of coder.context_files (D-224).
	ContextFiles []string
	// L0Bin is the foreman executable the script calls back into; empty is the running one.
	L0Bin string
	// AttachRoot holds the stored files of requirements (D-524) and Shell is the
	// configured headless browser sessions may render pages with; both empty
	// when the feature is off.
	AttachRoot, Shell string
	// ProdSocks, when set, gives every session its own prod socket (D-337).
	ProdSocks ProdSockets
}

func (s Session) Timeout() time.Duration {
	if s.SessionTimeout > 0 {
		return s.SessionTimeout
	}
	return ctxmd.DefaultTimeout
}

// CoderTurns is the turn limit a coder session really runs with: the
// configured one, or the context stage's default when none is set. The
// blueprint executor tells "out of turns" from a bad result by it.
func CoderTurns(configured int) int {
	if configured > 0 {
		return configured
	}
	return ctxmd.DefaultMaxTurns
}

func (s Session) env(job sched.SessionJob) (ctxmd.Env, error) {
	ad, err := s.NewAdapter(api.Role(job.Role), job.Lease)
	if err != nil {
		return ctxmd.Env{}, err
	}
	env := ctxmd.Env{Launcher: s.Launcher, Adapter: ad, Policy: s.Policy, Toolchain: s.Toolchain,
		Timeout: s.SessionTimeout, MaxTurns: s.MaxTurns}
	if s.BaseToolchain != nil && job.Role == sched.RoleCoder {
		env.BaseToolchain = func(ctx context.Context, r ctxmd.Request) (launch.Toolchain, error) {
			return s.BaseToolchain(ctx, filepath.Join(r.RunDir, "toolchain-base"))
		}
	}
	return env, nil
}

func (s Session) request(job sched.SessionJob) ctxmd.Request {
	in := briefInput(job.Brief)
	in.Inputs = ctxmd.WithInputPaths(job.RunDir, in.Inputs)
	in.Design = s.designRefs(job.RunDir, in.Design)
	if len(in.Design) > 0 {
		in.Shell = s.Shell
		in.RenderScripts = renderScripts(job.SessionRepo)
	}
	in.RunID = job.RunID
	if s.Rules != nil {
		in.Rules = s.Rules(job)
	}
	if job.Role == sched.RoleCoder {
		in.ProjectRules = projectRules(job.SessionRepo, s.ContextFiles)
	}
	text := ctxmd.Render(in)
	if s.ContextOf != nil {
		text = s.ContextOf(job)
	}
	var skills []ctxmd.SkillText
	for _, sk := range prompts.SkillsFor(job.Role, job.Brief.ReqKind) {
		skills = append(skills, ctxmd.SkillText{Name: sk.Name, Body: sk.Body})
	}
	return ctxmd.Request{RunID: job.RunID, StepID: job.StepID, Role: api.Role(job.Role), Model: job.Model, RunDir: job.RunDir,
		SessionRepo: job.SessionRepo, Context: text, Prompt: s.Prompt, AcceptanceIDs: job.Acceptance, ReadPaths: s.l0ReadPaths(job),
		Skills: skills, Inputs: in.Inputs, Design: in.Design}
}

// Start adds the adapter settings of the Run only when a session is about to
// be launched, never per poll of a running one, so a runExtra that hands out
// one script per call sees one call per launch.
func (s Session) Start(ctx context.Context, job sched.SessionJob, beforeLaunch func() error) (sched.Proc, error) {
	env, err := s.env(job)
	if err != nil {
		return nil, err
	}
	env.Policy.Path = s.sessionPath(job.RunDir)
	req := s.request(job)
	if s.Integ != nil && job.Role == sched.RoleCoder && job.SessionRepo != "" {
		// Best effort: without the ref a conflict brief cannot be followed, and
		// the next check says so; the Run itself does not depend on it.
		_, _ = s.Integ.SessionDefault(ctx, job.SessionRepo)
	}
	if s.RunExtra != nil {
		req.Extra = s.RunExtra(req.Role, req.StepID)
	}
	prep, err := env.Prepare(ctx, req)
	if err != nil {
		return nil, err
	}
	s.withL0Script(ctx, job, &prep.Inv)
	if err := beforeLaunch(); err != nil {
		return nil, err
	}
	s.openProdSock(&prep, job.RunID)
	h, err := env.Launcher.StartDetached(prep.Policy, prep.Inv.Argv, launch.Detached{
		RunDir: job.RunDir, Exe: s.Exe, Stdin: prep.Inv.Stdin, ExtraEnv: prep.Inv.Env,
		StdoutPath: filepath.Join(job.RunDir, "stdout.log"), StderrPath: filepath.Join(job.RunDir, "stderr.log"),
		// A pass-through launcher only starts the scripted model, which never runs go.
		NoGoCache: env.Launcher.PassThrough,
		// D-091: the launcher enforces the limit itself, not only the scheduler's ticks.
		Timeout: prep.Inv.Timeout, Limits: s.Limits,
	})
	if s.OnLaunch != nil {
		s.OnLaunch(err)
	}
	if err != nil {
		if s.ProdSocks != nil {
			s.ProdSocks.Close(job.RunID)
		}
		return nil, err
	}
	return h, nil
}

// exitOf is how the session process ended, nil when unknown (after a restart).
func exitOf(exited sched.Proc, timedOut bool) (*launch.Exit, bool) {
	if h, ok := exited.(*launch.Handle); ok && h != nil {
		e := h.Exit()
		return &e, timedOut || h.TimedOut()
	}
	return nil, timedOut
}

func (s Session) Collect(ctx context.Context, job sched.SessionJob, exited sched.Proc, timedOut bool) (model.Event, error) {
	if s.ProdSocks != nil {
		defer s.ProdSocks.Close(job.RunID) // also after a restart, when nothing is open
	}
	env, err := s.env(job)
	if err != nil {
		return model.Event{}, err
	}
	exit, timedOut := exitOf(exited, timedOut)
	req := s.request(job)
	return s.Finish(ctx, env, job, req, env.Collect(req, exit, timedOut))
}

func CodeFinish(_ context.Context, _ ctxmd.Env, _ sched.SessionJob, _ ctxmd.Request, res ctxmd.Result) (model.Event, error) {
	return stagecode.EventOf(res), nil
}

// ReviewMerger judges a reviewer's verdict and, for build and fix steps,
// squash-merges the step back (stagereview.Finish).
type ReviewMerger struct {
	Integ  *integrate.Dir
	Mirror *session.Mirror
	Ident  wsgit.Identity
}

func (w ReviewMerger) Finish(ctx context.Context, env ctxmd.Env, job sched.SessionJob, req ctxmd.Request, res ctxmd.Result) (model.Event, error) {
	rr := stagereview.Request{Session: req}
	if mb := job.MergeBack; mb != nil {
		rr.MergeBack = &stagereview.MergeBack{ReqID: mb.ReqID, StepID: mb.StepID, SessionRepo: mb.SessionRepo,
			SessionBranch: mb.SessionBranch, Subject: mb.Subject, Identity: w.Ident}
	}
	return stagereview.Finish(ctx, stagereview.Env{Session: env, Integ: w.Integ, Mirror: w.Mirror}, rr, res)
}

// designRefs resolves the design files of a brief (Src carries the requirement
// id until here) to their stored copy and their run directory path (D-524).
func (s Session) designRefs(runDir string, in []ctxmd.DesignRef) []ctxmd.DesignRef {
	out := make([]ctxmd.DesignRef, 0, len(in))
	for _, r := range in {
		out = append(out, ctxmd.WithDesignPaths(runDir, filepath.Join(s.AttachRoot, r.Src), ctxmd.DesignRef{Name: r.Name, Note: r.Note}))
	}
	return out
}
