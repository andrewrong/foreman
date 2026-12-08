package stages

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/spec/validate"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/role/intake"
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
	"github.com/andrewrong/foreman/prompts"
)

// The types in this file implement the interfaces internal/pipeline/sched
// defines (ports.go) over the stage, workspace, forge, harness and sandbox
// packages. They only map fields and call through: the scheduler decides, the
// stages act (D-078, MD-12).

const (
	// ModelTokenEnv is the variable the claude CLI reads its token from.
	ModelTokenEnv = "CLAUDE_CODE_OAUTH_TOKEN"
	// maxDiffBytes caps the diff given to a reviewer (D-162).
	maxDiffBytes = 40 << 10
)

// MergeSlot is the Gate resource of the merge slot of a repository. The Gate
// derives "github/base-health/<repo>" from it, and forge ingests the base
// health under ops.Repo.String(); both must agree, so this is the only place
// the key is built (RES-SLOTS, RES-BASE).
func MergeSlot(r ops.Repo) string { return "local/slots/merge/" + r.String() }

func opsCall(c sched.Call) ops.Call { return ops.Call{Priority: c.Priority, Caller: c.Caller} }

// LaunchProcs is recover.Procs over the sandbox launcher's pid.json and kill.
type LaunchProcs struct{}

func (LaunchProcs) ReadPid(runDir string) (recover.PidFile, bool, error) {
	pf, ok, err := launch.ReadPidFile(runDir)
	return recover.PidFile{Pid: pf.Pid, StartTime: pf.StartTime}, ok, err
}

func (LaunchProcs) Alive(pf recover.PidFile) bool { return ProcAlive(pf.Pid, pf.StartTime) }

// ProcAlive tells whether pid is still the session that started at start
// (foreman status shows it for every running Run, D-148).
func ProcAlive(pid int, start string) bool { return launch.PidFile{Pid: pid, StartTime: start}.Alive() }

func (LaunchProcs) ForgetPid(runDir string) error {
	if err := os.Remove(filepath.Join(runDir, launch.PidFileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (LaunchProcs) KillRun(runDir string) ([]int, error) { return launch.KillRun(runDir) }

// Forge is sched.Forge over forge/ops.
type Forge struct {
	Ops   *ops.Ops
	Repo  ops.Repo
	Integ *integrate.Dir
}

func (f Forge) EnsureFresh(ctx context.Context) error { return f.Ops.EnsureFresh(ctx) }

// RefreshBase: a failed poll is not fatal, the Gate then decides from what it has.
func (f Forge) RefreshBase(ctx context.Context, c sched.Call) {
	_, _ = f.Ops.Poll(ctx, opsCall(c), ops.PollInput{Repo: f.Repo, BaseBranch: f.Integ.Default, Active: true})
}

// Workspace is sched.Workspace over the mirror, session repos and the
// integration directory.
type Workspace struct {
	Git    *wsgit.Runner
	Mirror *session.Mirror
	Integ  *integrate.Dir
	Ident  wsgit.Identity
}

func (w Workspace) CreateSessionRepo(ctx context.Context, reqID, dir string) (string, error) {
	if err := w.Mirror.Update(ctx); err != nil {
		return "", err
	}
	// The integration directory must see the same default branch the session starts
	// from, or the plan gate's diff against it lists the owner's newer commits as the
	// author's changes.
	if err := w.Integ.SyncFromMirror(ctx); err != nil {
		return "", err
	}
	repo, err := session.Create(ctx, w.Git, w.Mirror, dir, session.Spec{ReqID: reqID, BaseBranch: w.Integ.Default, Identity: w.Ident})
	if err != nil {
		return "", err
	}
	return repo.Dir, nil
}

// AdoptRemote brings the requirement branch to the tip on GitHub (D-333) and, when
// that moved it, puts the new tip into the mirror and re-clones the coder's session
// repo from it, the way a merge-back does. A branch that is up to date leaves the
// session repo alone: its working tree may hold work that is not merged back yet.
func (w Workspace) AdoptRemote(ctx context.Context, reqID, sessionRepo, branch string) error {
	before, _ := w.Integ.BranchSHA(ctx, reqID)
	tip, err := w.Integ.AdoptRemote(ctx, reqID)
	if err != nil || tip == before {
		return err
	}
	if err := w.Mirror.ImportBranch(ctx, w.Integ.Path, branch); err != nil {
		return err
	}
	_, err = w.Mirror.Refresh(ctx, sessionRepo, session.Spec{ReqID: reqID, BaseBranch: branch, Identity: w.Ident})
	return err
}

// Packet is the review packet of a step, read in the integration directory
// (D-155, D-162).
func (w Workspace) Packet(ctx context.Context, d sched.DiffSpec) sched.ReviewPacket {
	base, head := w.Integ.StepRange(ctx, d.StepID, d.Branch, d.Base)
	p := w.Integ.ReviewPacket(ctx, base, head, maxDiffBytes)
	out := sched.ReviewPacket{Stat: p.Stat, Diff: p.Diff, Truncated: p.Truncated, DiffBytes: p.DiffBytes, Range: p.Range}
	for _, o := range p.Omitted {
		out.Omitted = append(out.Omitted, sched.OmittedFile(o))
	}
	if len(d.Items) > 0 { // D-294: the items no covers test of the whole history names
		if mb, err := w.Integ.MergeBase(ctx, head); err == nil {
			out.Uncovered, _ = stagecheck.UncoveredItems(ctx, w.Integ, mb, head, d.Items)
		}
	}
	return out
}

// Diff is read in the integration directory (never with a session repo as cwd).
func (w Workspace) Diff(ctx context.Context, d sched.DiffSpec) string {
	base, head := w.Integ.StepRange(ctx, d.StepID, d.Branch, d.Base)
	out, err := w.Git.Run(ctx, w.Integ.Path, "diff", "--no-color", base+"..."+head)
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
		Change: b.Change, StepID: b.StepID, StepGoal: b.StepGoal, Diff: b.Diff, Stat: b.Stat, Truncated: b.Truncated, Range: b.Range, Uncovered: b.Uncovered, RedGreenWarning: b.RedGreenWarning, Checks: b.Checks, Guidance: b.Guidance, Hint: b.Hint}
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
	for _, a := range b.Attempts {
		in.Attempts = append(in.Attempts, ctxmd.Attempt(a))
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
	env.Policy.Path = s.sessionPath()
	if s.BaseToolchain != nil && job.Role == sched.RoleCoder {
		env.BaseToolchain = func(ctx context.Context, r ctxmd.Request) (launch.Toolchain, error) {
			return s.BaseToolchain(ctx, filepath.Join(r.RunDir, "toolchain-base"))
		}
	}
	return env, nil
}

// sessionPath is the PATH of a session: the directory of the foreman
// executable first, so `foreman prod` resolves (D-341), then the configured
// one. Only the session gets it; git and the checks keep Policy.Path.
func (s Session) sessionPath() string {
	exe := s.Exe
	if exe == "" {
		var err error
		if exe, err = launch.SelfExe(); err != nil {
			return s.Policy.Path
		}
	}
	dir := filepath.Dir(exe)
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return s.Policy.Path // the sandbox policy refuses a PATH entry that does not exist (D-087)
	}
	if s.Policy.Path == "" {
		return dir
	}
	return dir + ":" + s.Policy.Path
}

func (s Session) request(job sched.SessionJob) ctxmd.Request {
	in := briefInput(job.Brief)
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
		Skills: skills}
}

// Start adds the adapter settings of the Run only when a session is about to
// be launched, never per poll of a running one, so a runExtra that hands out
// one script per call sees one call per launch.
func (s Session) Start(ctx context.Context, job sched.SessionJob, beforeLaunch func() error) (sched.Proc, error) {
	env, err := s.env(job)
	if err != nil {
		return nil, err
	}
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
		Timeout: prep.Inv.Timeout,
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

// Check is sched.CheckStage over stage/check.
type Check struct {
	Integ        *integrate.Dir
	Mirror       *session.Mirror // D-154: updated and merged into the head before L0
	Launcher     launch.Launcher
	Toolchain    launch.ToolchainSource
	Policy       policy.Inputs // L0 runs AI-written code in a throwaway checkout: the session's deny-write list, integrate/ included
	Forbidden    []string
	L0           [][]string
	L0FullOn     []string
	L0Timeout    time.Duration                    // l0_budget.timeout: the limit of one L0 command (D-195)
	Clock        clock.Clock                      // times L0Timeout
	Profiles     []model.Profile                  // D-135; nil: l0 runs as configured
	Override     map[string]model.ProfileOverride // [profile.<lang>] and the legacy l0 as [profile.go] l0
	Routing      stagecheck.Routing               // D-105; nil in tests
	Ident        wsgit.Identity                   // identity of the session repo a merge-back refreshes (S41f)
	TermsPath    string                           // the owner's terms list, for the privacy scan (D-131 1)
	ProjectTerms string                           // the project's own list, added to termsPath (D-127 2)
	OwnSecrets   []string                         // values foreman holds; a diff that adds one is refused (D-287)
	Warn         func(string)                     // receives advisory privacy findings (D-287)
}

func (c Check) Env() stagecheck.Env {
	return stagecheck.Env{Integ: c.Integ, Launcher: c.Launcher, Policy: c.Policy, Toolchain: c.Toolchain, Forbidden: c.Forbidden, L0Timeout: c.L0Timeout, Clock: c.Clock}
}

func (c Check) Run(ctx context.Context, job sched.CheckJob) (model.Event, error) {
	ev, err := c.l0Run(ctx, job)
	if mb := job.MergeBack; err == nil && mb != nil && ev.Name == model.EventCheckPass { // S41f: no review follows this step, so merge it back now
		return stagereview.MergeOnly(ctx, stagereview.Env{Integ: c.Integ, Mirror: c.Mirror}, stagereview.MergeBack{ReqID: mb.ReqID, StepID: mb.StepID,
			SessionRepo: mb.SessionRepo, SessionBranch: mb.SessionBranch, Subject: mb.Subject, Identity: c.Ident}, ev)
	}
	return ev, err
}

func (c Check) runEnv() stagecheck.Env {
	return stagecheck.Env{Integ: c.Integ, Mirror: c.Mirror, Launcher: c.Launcher, Policy: c.Policy, Toolchain: c.Toolchain, Forbidden: c.Forbidden, L0Timeout: c.L0Timeout, Clock: c.Clock, Gate: privguard.PushGate{TermsPath: c.TermsPath, ProjectTermsPath: c.ProjectTerms, OwnSecrets: c.OwnSecrets, Warn: c.Warn}, Routing: c.Routing}
}

func (c Check) l0Run(ctx context.Context, job sched.CheckJob) (model.Event, error) {
	return stagecheck.Run(ctx, c.runEnv(),
		stagecheck.Request{RunID: job.RunID, StepID: job.StepID, SessionRepo: job.SessionRepo, SessionBranch: job.SessionBranch,
			RunDir: job.RunDir, Commands: c.L0, FullOn: c.L0FullOn, Profiles: c.Profiles, Override: c.Override, Acceptance: accItems(job.Acceptance), CIItems: ciItems(job.CIItems), RedGreen: job.RedGreen})
}

// accItems is the executable acceptance of a check job as the check stage's items (D-238).
func accItems(in []sched.AccCmd) []stagecheck.AcceptanceItem {
	out := make([]stagecheck.AcceptanceItem, len(in))
	for i, a := range in {
		out[i] = stagecheck.AcceptanceItem{ID: a.ID, Command: a.Command}
	}
	return out
}

// ciItems is the verify=ci items of a check job as the check stage's items (D-296).
func ciItems(in []sched.CIItem) []stagecheck.CIItem {
	out := make([]stagecheck.CIItem, len(in))
	for i, c := range in {
		out[i] = stagecheck.CIItem{ID: c.ID, Jobs: c.Jobs}
	}
	return out
}

// Integrate is sched.IntegrateStage over stage/integrate.
type Integrate struct {
	Integ  *integrate.Dir
	Mirror *session.Mirror
	Ops    *ops.Ops
	Repo   ops.Repo
	// bodyAppend and bodyMustMatch are the project's pr.body_append and
	// pr.body_must_match (D-100, D-101).
	BodyAppend    string
	BodyMustMatch []string
	BodyCheck     []string                    // pr.body_check (D-165); runBodyCheck runs it
	MigrationDirs []string                    // pr.migration_dirs (D-235); set from Live
	BodyDerive    []string                    // pr.body_derive (D-258); set from Live
	Derived       *stageintegrate.DeriveCache // pr.body_derive output (D-258), kept across polls; one per project
	RunBodyCheck  func(ctx context.Context, argv []string, head, body string) (stagecheck.BodyCheckResult, error)
	// live (Config.PRLive) overrides the five pr.* fields (BodyAppend, BodyMustMatch, BodyCheck, MigrationDirs, BodyDerive) with the configuration in force.
	Live    func(project string) schema.PR
	Project string
	Log     *slog.Logger // D-186: pr_opened and ci_timing records; nil logs nothing
	// CIObs sees every l1_pass and l1_fail event of a requirement (D-192: the
	// first CI result); nil observes nothing.
	CIObs func(ctx context.Context, req string, ev model.Event)
	// check makes the PR title and body privguard.Checked: P2 plus the owner's
	// terms list, a hit line replaced (D-124 4, D-126 2); an error stops the PR
	// text from going out.
	Check privguard.Checker
}

func (i Integrate) Run(ctx context.Context, job sched.IntegrateJob) (sched.IntegrateResult, error) {
	if i.Live != nil {
		pr := i.Live(i.Project)
		i.BodyAppend, i.BodyMustMatch, i.BodyCheck, i.MigrationDirs, i.BodyDerive = pr.BodyAppend, pr.BodyMustMatch, pr.BodyCheck, pr.MigrationDirs, pr.BodyDerive
	}
	body := i.withCoverage(ctx, job)
	res, err := stageintegrate.Run(ctx, stageintegrate.Env{Integ: i.Integ, Ops: i.Ops, Repo: i.Repo, Check: i.Check, Mirror: i.Mirror, BodyCheck: i.RunBodyCheck, Derived: i.Derived, Log: i.Log},
		stageintegrate.Request{ReqID: job.ReqID, Title: job.Title, Body: body, BodyAppend: i.BodyAppend, BodyMustMatch: i.BodyMustMatch, BodyCheck: i.BodyCheck, BodyDerive: i.BodyDerive, MigrationDirs: i.MigrationDirs, PR: job.PR, Priority: job.Call.Priority,
			Caller: job.Call.Caller, DeadlinePassed: job.DeadlinePassed, Reruns: job.Reruns, MarkRerun: job.MarkRerun,
			PushedHead: job.PushedHead, PollDue: job.PollDue, SessionRepo: job.SessionRepo, CIJobs: job.CIJobs})
	i.logTiming(job.ReqID, res)
	if i.CIObs != nil && res.Event != nil {
		i.CIObs(ctx, job.ReqID, *res.Event)
	}
	return sched.IntegrateResult{PR: res.PR, Head: res.Head, Event: res.Event, Pushed: res.Pushed, Polled: res.Polled}, err
}

// withCoverage is the job's body with the red-green table appended (D-282): one row per
// acceptance item with its tests, the commit that made them red and the final verdict,
// read from the requirement branch's history. A branch whose history cannot be read
// sends the body without the table; the gate already judged the history.
func (i Integrate) withCoverage(ctx context.Context, job sched.IntegrateJob) string {
	if len(job.Coverage) == 0 || i.Integ == nil {
		return job.Body
	}
	head, err := i.Integ.BranchSHA(ctx, job.ReqID)
	if err != nil {
		return job.Body
	}
	base, err := i.Integ.MergeBase(ctx, head)
	if err != nil {
		return job.Body
	}
	items := make([]stagecheck.CoverItem, len(job.Coverage))
	for n, a := range job.Coverage {
		items[n] = stagecheck.CoverItem{ID: a.ID, Text: a.Text}
	}
	table, err := stagecheck.CoverageTable(ctx, i.Integ, base, head, items)
	if err != nil {
		return job.Body
	}
	return strings.TrimRight(job.Body, "\n") + "\n\n## 验收条目与测试\n\n" + table
}

// Merge is sched.MergeStage over stage/merge.
type Merge struct {
	Ops        *ops.Ops
	Repo       ops.Repo
	Integ      *integrate.Dir
	Mirror     *session.Mirror
	Guardrails []model.Guardrail
	CoAuthor   wsgit.Identity
	Check      privguard.Checker
	// home is FOREMAN_HOME: a merged pull request is reported to the keeper
	// there (D-136); empty turns that off.
	Home string
}

func (m Merge) Run(ctx context.Context, job sched.MergeJob) (sched.MergeResult, error) {
	res, err := stagemerge.Run(ctx, stagemerge.Env{Ops: m.Ops, Repo: m.Repo, Integ: m.Integ, Mirror: m.Mirror, Guardrails: m.Guardrails, CoAuthor: m.CoAuthor, Check: m.Check},
		stagemerge.Request{ReqID: job.ReqID, PR: job.PR, Head: job.Head, Priority: job.Call.Priority, Caller: job.Call.Caller,
			LastReviewed: job.LastReviewed, GuardrailApproved: job.GuardrailApproved, Reruns: job.Reruns,
			MarkRerun: job.MarkRerun, DeadlinePassed: job.DeadlinePassed, CIJobs: job.CIJobs})
	if err == nil && m.Home != "" && res.Event != nil && res.Event.Name == model.EventMerged {
		files, warn := m.queueDeploy(ctx, job.Head)
		res.Warnings = append(res.Warnings, warn...)
		res.Event.Files = files // D-331: what decides complete-at-merge
	}
	return sched.MergeResult{Head: res.Head, Event: res.Event, Warnings: res.Warnings}, err
}

// queueDeploy lists the files the merged head changed (the local mirror has not
// seen the squash commit yet, so the diff is the pull request's) and queues
// them. Failures are warnings: the merge itself is done.
func (m Merge) queueDeploy(ctx context.Context, head string) (files []string, warnings []string) {
	files, err := m.Integ.PRFiles(ctx, head)
	if err != nil {
		warnings = append(warnings, "keeper: changed files unknown, hold paths assumed: "+err.Error())
		files = nil
	}
	if err := deploy.Enqueue(m.Home, deploy.Request{Repo: m.Repo.String(), Files: files}); err != nil {
		warnings = append(warnings, "keeper: deploy request not queued: "+err.Error())
	}
	return files, warnings
}

// IntakeStage is sched.SessionStage of the intake: the session machinery of
// Session, but the context is the intake's and the output is draft.json and
// reply.md, judged by role/intake.
type IntakeStage struct {
	Session
	Env validate.LocalEnv // what the project's L0 provides (D-296)
}

// NewIntake derives the intake stage from the role base stage.
func NewIntake(base Session, env validate.LocalEnv) IntakeStage {
	base.Prompt = ctxmd.IntakePrompt()
	base.ContextOf = func(job sched.SessionJob) string { return ctxmd.RenderIntake(*job.Intake) }
	return IntakeStage{base, env}
}

func (i IntakeStage) Collect(_ context.Context, job sched.SessionJob, exited sched.Proc, timedOut bool) (model.Event, error) {
	env, err := i.env(job)
	if err != nil {
		return model.Event{}, err
	}
	exit, timedOut := exitOf(exited, timedOut)
	raw, ev := env.CollectRaw(i.request(job), exit, timedOut, intake.DraftFile)
	reply, _ := os.ReadFile(filepath.Join(job.RunDir, intake.ReplyFile)) // nil when the session wrote none
	return intake.Finish(raw, reply, ev, job.Intake.ReqID, i.Env), nil
}
