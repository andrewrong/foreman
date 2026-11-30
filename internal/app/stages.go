package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/role/planner"
	"github.com/andrewrong/foreman/internal/role/rescuer"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/spec/model"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	stagecode "github.com/andrewrong/foreman/internal/stage/code"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
	stageintegrate "github.com/andrewrong/foreman/internal/stage/integrate"
	stagemerge "github.com/andrewrong/foreman/internal/stage/merge"
	stagereview "github.com/andrewrong/foreman/internal/stage/review"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// The types in this file implement the interfaces internal/pipeline/sched
// defines (ports.go) over the stage, workspace, forge, harness and sandbox
// packages. They only map fields and call through: the scheduler decides, the
// stages act (D-078, MD-12).

const (
	// modelTokenEnv is the variable the claude CLI reads its token from.
	modelTokenEnv = "CLAUDE_CODE_OAUTH_TOKEN"
	// maxDiffBytes caps the diff given to a reviewer (D-162).
	maxDiffBytes = 40 << 10
)

// MergeSlot is the Gate resource of the merge slot of a repository. The Gate
// derives "github/base-health/<repo>" from it, and forge ingests the base
// health under ops.Repo.String(); both must agree, so this is the only place
// the key is built (RES-SLOTS, RES-BASE).
func MergeSlot(r ops.Repo) string { return "local/slots/merge/" + r.String() }

func opsCall(c sched.Call) ops.Call { return ops.Call{Priority: c.Priority, Caller: c.Caller} }

// launchProcs is recover.Procs over the sandbox launcher's pid.json and kill.
type launchProcs struct{}

func (launchProcs) ReadPid(runDir string) (recover.PidFile, bool, error) {
	pf, ok, err := launch.ReadPidFile(runDir)
	return recover.PidFile{Pid: pf.Pid, StartTime: pf.StartTime}, ok, err
}

func (launchProcs) Alive(pf recover.PidFile) bool { return ProcAlive(pf.Pid, pf.StartTime) }

// ProcAlive tells whether pid is still the session that started at start
// (foreman status shows it for every running Run, D-148).
func ProcAlive(pid int, start string) bool { return launch.PidFile{Pid: pid, StartTime: start}.Alive() }

func (launchProcs) ForgetPid(runDir string) error {
	if err := os.Remove(filepath.Join(runDir, launch.PidFileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (launchProcs) KillRun(runDir string) ([]int, error) { return launch.KillRun(runDir) }

// forgeAdapter is sched.Forge over forge/ops.
type forgeAdapter struct {
	ops   *ops.Ops
	repo  ops.Repo
	integ *integrate.Dir
}

func (f forgeAdapter) EnsureFresh(ctx context.Context) error { return f.ops.EnsureFresh(ctx) }

// RefreshBase: a failed poll is not fatal, the Gate then decides from what it has.
func (f forgeAdapter) RefreshBase(ctx context.Context, c sched.Call) {
	_, _ = f.ops.Poll(ctx, opsCall(c), ops.PollInput{Repo: f.repo, BaseBranch: f.integ.Default, Active: true})
}

// workspaceAdapter is sched.Workspace over the mirror, session repos and the
// integration directory.
type workspaceAdapter struct {
	git    *wsgit.Runner
	mirror *session.Mirror
	integ  *integrate.Dir
	ident  wsgit.Identity
}

func (w workspaceAdapter) CreateSessionRepo(ctx context.Context, reqID, dir string) (string, error) {
	if err := w.mirror.Update(ctx); err != nil {
		return "", err
	}
	repo, err := session.Create(ctx, w.git, w.mirror, dir, session.Spec{ReqID: reqID, BaseBranch: w.integ.Default, Identity: w.ident})
	if err != nil {
		return "", err
	}
	return repo.Dir, nil
}

// Packet is the review packet of a step, read in the integration directory
// (D-155, D-162).
func (w workspaceAdapter) Packet(ctx context.Context, d sched.DiffSpec) sched.ReviewPacket {
	base, head := w.integ.StepRange(ctx, d.StepID, d.Branch, d.Base)
	p := w.integ.ReviewPacket(ctx, base, head, maxDiffBytes)
	out := sched.ReviewPacket{Stat: p.Stat, Diff: p.Diff, Truncated: p.Truncated, DiffBytes: p.DiffBytes, Range: p.Range}
	for _, o := range p.Omitted {
		out.Omitted = append(out.Omitted, sched.OmittedFile(o))
	}
	return out
}

// Diff is read in the integration directory (never with a session repo as cwd).
func (w workspaceAdapter) Diff(ctx context.Context, d sched.DiffSpec) string {
	base, head := w.integ.StepRange(ctx, d.StepID, d.Branch, d.Base)
	out, err := w.git.Run(ctx, w.integ.Path, "diff", "--no-color", base+"..."+head)
	if err != nil {
		return ""
	}
	if len(out) > maxDiffBytes {
		out = out[:maxDiffBytes] + "\n... diff cut here; read the rest from the repository\n"
	}
	return out
}

// briefInput converts the scheduler's Brief to the input of context.md.
func briefInput(b sched.Brief) ctxmd.Input {
	in := ctxmd.Input{Role: b.Role, Constitution: b.Constitution, Goal: b.Goal, Boundaries: b.Boundaries,
		StepID: b.StepID, StepGoal: b.StepGoal, Diff: b.Diff, Stat: b.Stat, Truncated: b.Truncated, Range: b.Range, Checks: b.Checks, Guidance: b.Guidance, Hint: b.Hint}
	for _, o := range b.Omitted {
		in.Omitted = append(in.Omitted, ctxmd.Omitted(o))
	}
	for _, a := range b.Outcome {
		in.Outcome = append(in.Outcome, ctxmd.Acc(a))
	}
	for _, a := range b.StepAcceptance {
		in.StepAcceptance = append(in.StepAcceptance, ctxmd.Acc(a))
	}
	for _, o := range b.Others {
		in.Others = append(in.Others, ctxmd.StepLine(o))
	}
	for _, f := range b.OpenFindings {
		in.OpenFindings = append(in.OpenFindings, ctxmd.FindingLine(f))
	}
	for _, a := range b.Attempts {
		in.Attempts = append(in.Attempts, ctxmd.Attempt(a))
	}
	if b.LastFailure != nil {
		in.LastFailure = &ctxmd.Failure{FailingTests: b.LastFailure.FailingTests, LogTail: b.LastFailure.LogTail, Repeats: b.LastFailure.Repeats}
	}
	return in
}

// sessionStage is sched.SessionStage of the code and review stages.
type sessionStage struct {
	prompt     string
	launcher   launch.Launcher
	toolchain  launch.ToolchainSource
	policy     policy.Inputs
	exe        string // foreman binary serving launch.FlagRunSession; empty: os.Args[0]
	newAdapter func(role api.Role, lease *gate.Lease) (api.Adapter, error)
	timeout    time.Duration // 0: ctxmd.DefaultTimeout
	maxTurns   int           // 0: ctxmd.DefaultMaxTurns
	runExtra   func(role api.Role, stepID string) map[string]string
	// onLaunch, if set, sees the outcome of every session process start; the
	// daemon's /health reads it (D-140).
	onLaunch func(error)
	// contextOf renders context.md; nil means the step context of ctxmd.Render.
	contextOf func(job sched.SessionJob) string
	// rules returns the language rules to put into context.md (D-020); nil: none.
	rules  func(job sched.SessionJob) []string
	finish func(ctx context.Context, env ctxmd.Env, job sched.SessionJob, req ctxmd.Request, res ctxmd.Result) (model.Event, error)
}

func (s sessionStage) Timeout() time.Duration {
	if s.timeout > 0 {
		return s.timeout
	}
	return ctxmd.DefaultTimeout
}

func (s sessionStage) env(job sched.SessionJob) (ctxmd.Env, error) {
	ad, err := s.newAdapter(api.Role(job.Role), job.Lease)
	if err != nil {
		return ctxmd.Env{}, err
	}
	return ctxmd.Env{Launcher: s.launcher, Adapter: ad, Policy: s.policy, Toolchain: s.toolchain,
		Timeout: s.timeout, MaxTurns: s.maxTurns}, nil
}

func (s sessionStage) request(job sched.SessionJob) ctxmd.Request {
	in := briefInput(job.Brief)
	in.RunID = job.RunID
	if s.rules != nil {
		in.Rules = s.rules(job)
	}
	text := ctxmd.Render(in)
	if s.contextOf != nil {
		text = s.contextOf(job)
	}
	return ctxmd.Request{RunID: job.RunID, StepID: job.StepID, Role: api.Role(job.Role), Model: job.Model, RunDir: job.RunDir,
		SessionRepo: job.SessionRepo, Context: text, Prompt: s.prompt, AcceptanceIDs: job.Acceptance}
}

// Start adds the adapter settings of the Run only when a session is about to
// be launched, never per poll of a running one, so a runExtra that hands out
// one script per call sees one call per launch.
func (s sessionStage) Start(ctx context.Context, job sched.SessionJob, beforeLaunch func() error) (sched.Proc, error) {
	env, err := s.env(job)
	if err != nil {
		return nil, err
	}
	req := s.request(job)
	if s.runExtra != nil {
		req.Extra = s.runExtra(req.Role, req.StepID)
	}
	prep, err := env.Prepare(ctx, req)
	if err != nil {
		return nil, err
	}
	if err := beforeLaunch(); err != nil {
		return nil, err
	}
	h, err := env.Launcher.StartDetached(prep.Policy, prep.Inv.Argv, launch.Detached{
		RunDir: job.RunDir, Exe: s.exe, Stdin: prep.Inv.Stdin, ExtraEnv: prep.Inv.Env,
		StdoutPath: filepath.Join(job.RunDir, "stdout.log"), StderrPath: filepath.Join(job.RunDir, "stderr.log"),
		// A pass-through launcher only starts the scripted model, which never runs go.
		NoGoCache: env.Launcher.PassThrough,
		// D-091: the launcher enforces the limit itself, not only the scheduler's ticks.
		Timeout: prep.Inv.Timeout,
	})
	if s.onLaunch != nil {
		s.onLaunch(err)
	}
	if err != nil {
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

func (s sessionStage) Collect(ctx context.Context, job sched.SessionJob, exited sched.Proc, timedOut bool) (model.Event, error) {
	env, err := s.env(job)
	if err != nil {
		return model.Event{}, err
	}
	exit, timedOut := exitOf(exited, timedOut)
	req := s.request(job)
	return s.finish(ctx, env, job, req, env.Collect(req, exit, timedOut))
}

// rawStage is sched.SessionStage of a role whose output is a file judged by its
// role package: the planner's plan.json, the rescuer's result.json (D-112, run
// under the reviewer's sandbox policy).
type rawStage struct {
	sessionStage
	file   string
	finish func(raw []byte, ev model.Event, job sched.SessionJob) model.Event
}

func newPlannerStage(base sessionStage) rawStage {
	base.prompt = ctxmd.PlannerPrompt()
	base.contextOf = func(job sched.SessionJob) string { return ctxmd.RenderPlanner(*job.Plan) }
	return rawStage{base, planner.File, func(raw []byte, ev model.Event, job sched.SessionJob) model.Event {
		return planner.Finish(raw, ev, *job.Plan)
	}}
}

func newRescuerStage(base sessionStage) rawStage {
	base.prompt = ctxmd.RescuerPrompt()
	base.contextOf = func(job sched.SessionJob) string { return ctxmd.RenderRescuer(*job.Rescue) }
	return rawStage{base, rescuer.File, func(raw []byte, ev model.Event, job sched.SessionJob) model.Event {
		return rescuer.Finish(raw, ev, *job.Rescue)
	}}
}

func (p rawStage) Collect(_ context.Context, job sched.SessionJob, exited sched.Proc, timedOut bool) (model.Event, error) {
	env, err := p.env(job)
	if err != nil {
		return model.Event{}, err
	}
	exit, timedOut := exitOf(exited, timedOut)
	raw, ev := env.CollectRaw(p.request(job), exit, timedOut, p.file)
	return p.finish(raw, ev, job), nil
}

func codeFinish(_ context.Context, _ ctxmd.Env, _ sched.SessionJob, _ ctxmd.Request, res ctxmd.Result) (model.Event, error) {
	return stagecode.EventOf(res), nil
}

// reviewMerger judges a reviewer's verdict and, for build and fix steps,
// squash-merges the step back (stagereview.Finish).
type reviewMerger struct {
	integ  *integrate.Dir
	mirror *session.Mirror
	ident  wsgit.Identity
}

func (w reviewMerger) finish(ctx context.Context, env ctxmd.Env, job sched.SessionJob, req ctxmd.Request, res ctxmd.Result) (model.Event, error) {
	rr := stagereview.Request{Session: req}
	if mb := job.MergeBack; mb != nil {
		rr.MergeBack = &stagereview.MergeBack{ReqID: mb.ReqID, StepID: mb.StepID, SessionRepo: mb.SessionRepo,
			SessionBranch: mb.SessionBranch, Subject: mb.Subject, Identity: w.ident}
	}
	return stagereview.Finish(ctx, stagereview.Env{Session: env, Integ: w.integ, Mirror: w.mirror}, rr, res)
}

// checkStage is sched.CheckStage over stage/check.
type checkStage struct {
	integ        *integrate.Dir
	mirror       *session.Mirror // D-154: updated and merged into the head before L0
	launcher     launch.Launcher
	toolchain    launch.ToolchainSource
	policy       policy.Inputs // L0 runs AI-written code in a throwaway checkout: the session's deny-write list, integrate/ included
	forbidden    []string
	l0           [][]string
	l0FullOn     []string
	profiles     []model.Profile                  // D-135; nil: l0 runs as configured
	override     map[string]model.ProfileOverride // [profile.<lang>] and the legacy l0 as [profile.go] l0
	routing      stagecheck.Routing               // D-105; nil in tests
	ident        wsgit.Identity                   // identity of the session repo a merge-back refreshes (S41f)
	termsPath    string                           // the owner's terms list, for the privacy scan (D-131 1)
	projectTerms string                           // the project's own list, added to termsPath (D-127 2)
}

func (c checkStage) env() stagecheck.Env {
	return stagecheck.Env{Integ: c.integ, Launcher: c.launcher, Policy: c.policy, Toolchain: c.toolchain, Forbidden: c.forbidden}
}

func (c checkStage) Run(ctx context.Context, job sched.CheckJob) (model.Event, error) {
	ev, err := c.l0Run(ctx, job)
	if mb := job.MergeBack; err == nil && mb != nil && ev.Name == model.EventCheckPass { // S41f: no review follows this step, so merge it back now
		return stagereview.MergeOnly(ctx, stagereview.Env{Integ: c.integ, Mirror: c.mirror}, stagereview.MergeBack{ReqID: mb.ReqID, StepID: mb.StepID,
			SessionRepo: mb.SessionRepo, SessionBranch: mb.SessionBranch, Subject: mb.Subject, Identity: c.ident}, ev)
	}
	return ev, err
}

func (c checkStage) l0Run(ctx context.Context, job sched.CheckJob) (model.Event, error) {
	return stagecheck.Run(ctx, stagecheck.Env{Integ: c.integ, Mirror: c.mirror, Launcher: c.launcher, Policy: c.policy, Toolchain: c.toolchain, Forbidden: c.forbidden, Gate: privguard.PushGate{TermsPath: c.termsPath, ProjectTermsPath: c.projectTerms}, Routing: c.routing},
		stagecheck.Request{RunID: job.RunID, StepID: job.StepID, SessionRepo: job.SessionRepo, SessionBranch: job.SessionBranch,
			RunDir: job.RunDir, Commands: c.l0, FullOn: c.l0FullOn, Profiles: c.profiles, Override: c.override})
}

// integrateStage is sched.IntegrateStage over stage/integrate.
type integrateStage struct {
	integ  *integrate.Dir
	mirror *session.Mirror
	ops    *ops.Ops
	repo   ops.Repo
	// bodyAppend and bodyMustMatch are the project's pr.body_append and
	// pr.body_must_match (D-100, D-101).
	bodyAppend    string
	bodyMustMatch []string
	bodyCheck     []string // pr.body_check (D-165); runBodyCheck runs it
	runBodyCheck  func(ctx context.Context, argv []string, head, body string) (stagecheck.BodyCheckResult, error)
	// live (Config.PRLive) overrides all three with the configuration in force.
	live    func(project string) schema.PR
	project string
	// check makes the PR title and body privguard.Checked: P2 plus the owner's
	// terms list, a hit line replaced (D-124 4, D-126 2); an error stops the PR
	// text from going out.
	check privguard.Checker
}

func (i integrateStage) Run(ctx context.Context, job sched.IntegrateJob) (sched.IntegrateResult, error) {
	if i.live != nil {
		pr := i.live(i.project)
		i.bodyAppend, i.bodyMustMatch, i.bodyCheck = pr.BodyAppend, pr.BodyMustMatch, pr.BodyCheck
	}
	res, err := stageintegrate.Run(ctx, stageintegrate.Env{Integ: i.integ, Ops: i.ops, Repo: i.repo, Check: i.check, Mirror: i.mirror, BodyCheck: i.runBodyCheck},
		stageintegrate.Request{ReqID: job.ReqID, Title: job.Title, Body: job.Body, BodyAppend: i.bodyAppend, BodyMustMatch: i.bodyMustMatch, BodyCheck: i.bodyCheck, PR: job.PR, Priority: job.Call.Priority,
			Caller: job.Call.Caller, DeadlinePassed: job.DeadlinePassed, Reruns: job.Reruns, MarkRerun: job.MarkRerun,
			PushedHead: job.PushedHead, PollDue: job.PollDue, SessionRepo: job.SessionRepo})
	return sched.IntegrateResult{PR: res.PR, Head: res.Head, Event: res.Event, Pushed: res.Pushed, Polled: res.Polled}, err
}

// mergeStage is sched.MergeStage over stage/merge.
type mergeStage struct {
	ops        *ops.Ops
	repo       ops.Repo
	integ      *integrate.Dir
	mirror     *session.Mirror
	guardrails []model.Guardrail
	coAuthor   wsgit.Identity
	check      privguard.Checker
	// home is FOREMAN_HOME: a merged pull request is reported to the keeper
	// there (D-136); empty turns that off.
	home string
}

func (m mergeStage) Run(ctx context.Context, job sched.MergeJob) (sched.MergeResult, error) {
	res, err := stagemerge.Run(ctx, stagemerge.Env{Ops: m.ops, Repo: m.repo, Integ: m.integ, Mirror: m.mirror, Guardrails: m.guardrails, CoAuthor: m.coAuthor, Check: m.check},
		stagemerge.Request{ReqID: job.ReqID, PR: job.PR, Head: job.Head, Priority: job.Call.Priority, Caller: job.Call.Caller,
			LastReviewed: job.LastReviewed, GuardrailApproved: job.GuardrailApproved, Reruns: job.Reruns,
			MarkRerun: job.MarkRerun, DeadlinePassed: job.DeadlinePassed})
	if err == nil && m.home != "" && res.Event != nil && res.Event.Name == model.EventMerged {
		res.Warnings = append(res.Warnings, m.queueDeploy(ctx, job.Head)...)
	}
	return sched.MergeResult{Head: res.Head, Event: res.Event, Warnings: res.Warnings}, err
}

// queueDeploy lists the files the merged head changed (the local mirror has not
// seen the squash commit yet, so the diff is the pull request's) and queues
// them. Failures are warnings: the merge itself is done.
func (m mergeStage) queueDeploy(ctx context.Context, head string) (warnings []string) {
	files, err := m.integ.PRFiles(ctx, head)
	if err != nil {
		warnings = append(warnings, "keeper: changed files unknown, hold paths assumed: "+err.Error())
		files = nil
	}
	if err := deploy.Enqueue(m.home, deploy.Request{Repo: m.repo.String(), Files: files}); err != nil {
		warnings = append(warnings, "keeper: deploy request not queued: "+err.Error())
	}
	return warnings
}
