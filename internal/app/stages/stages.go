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
	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/role/intake"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/suite"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
	stageintegrate "github.com/andrewrong/foreman/internal/stage/integrate"
	stagemerge "github.com/andrewrong/foreman/internal/stage/merge"
	stagereview "github.com/andrewrong/foreman/internal/stage/review"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/session"
	"github.com/andrewrong/privguard"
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
// Limits and Clock are those of the watchdog put back on an adopted session.
type LaunchProcs struct {
	Limits launch.Limits
	Clock  clock.Clock
}

// Watch puts the CPU watchdog on a session an earlier daemon started (D-680).
func (p LaunchProcs) Watch(runDir string, pid int) { p.Limits.Rewatch(p.Clock, runDir, pid) }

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
	// Guardrails is the H6 path list; the files of a review packet it matches are
	// named to the reviewer (D-555).
	Guardrails []model.Guardrail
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
	_, err = w.Mirror.Refresh(ctx, sessionRepo, session.Spec{ReqID: reqID, BaseBranch: branch, DefaultBranch: w.Integ.Default, Identity: w.Ident})
	return err
}

// Packet is the review packet of a step, read in the integration directory
// (D-155, D-162).
func (w Workspace) Packet(ctx context.Context, d sched.DiffSpec) sched.ReviewPacket {
	base, head := w.Integ.StepRange(ctx, d.StepID, d.Branch, d.Base)
	p := w.Integ.ReviewPacket(ctx, base, head, maxDiffBytes)
	out := sched.ReviewPacket{Stat: p.Stat, Diff: p.Diff, Truncated: p.Truncated, DiffBytes: p.DiffBytes, Range: p.Range}
	for _, f := range p.Files {
		if len(model.Hits(w.Guardrails, []string{f})) > 0 {
			out.Guarded = append(out.Guarded, f)
		}
	}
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
	out = w.Integ.NameBinaries(ctx, out)
	if len(out) > maxDiffBytes {
		out = out[:maxDiffBytes] + "\n... diff cut here; read the rest from the repository\n"
	}
	return out
}

// Check is sched.CheckStage over stage/check.
type Check struct {
	// Suites keeps whole suites to one at a time and one pass per tree (D-731).
	Suites       suite.Runs
	CI           *ops.Ops // CI results of a head, for the health check (D-732)
	Repo         ops.Repo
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
	Proof        stagecheck.GateProof             // records each privacy gate run (D-692)
	OwnSecrets   []string                         // values foreman holds; a diff that adds one is refused (D-287)
	Warn         func(string)                     // receives advisory privacy findings (D-287)
	Approved     func() []privguard.ApprovedImage // the project's approved images (D-636)
}

func (c Check) Env() stagecheck.Env {
	return stagecheck.Env{Integ: c.Integ, Launcher: c.Launcher, Policy: c.Policy, Toolchain: c.Toolchain, Forbidden: c.Forbidden, L0Timeout: c.L0Timeout, Clock: c.Clock, Suites: c.Suites}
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
	return stagecheck.Env{Integ: c.Integ, Mirror: c.Mirror, Launcher: c.Launcher, Policy: c.Policy, Toolchain: c.Toolchain, Forbidden: c.Forbidden, L0Timeout: c.L0Timeout, Clock: c.Clock, Gate: privguard.PushGate{TermsPath: c.TermsPath, ProjectTermsPath: c.ProjectTerms, OwnSecrets: c.OwnSecrets, Warn: c.Warn, Approved: c.Approved}, Proof: c.Proof, Routing: c.Routing, Suites: c.Suites}
}

func (c Check) l0Run(ctx context.Context, job sched.CheckJob) (model.Event, error) {
	if s, ok := c.Suites.(*SuiteRuns); ok {
		if err := s.Rechecking(ctx, job.SessionBranch); err != nil {
			return model.Event{}, err
		}
	}
	return stagecheck.Run(ctx, c.runEnv(),
		stagecheck.Request{RunID: job.RunID, StepID: job.StepID, SessionRepo: job.SessionRepo, SessionBranch: job.SessionBranch,
			RunDir: job.RunDir, Commands: c.L0, FullOn: c.L0FullOn, Profiles: c.Profiles, Override: c.Override, Acceptance: accItems(job.Acceptance), CIItems: ciItems(job.CIItems)})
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
	Suites *SuiteRuns // the CI jobs suites were left to (D-732); nil: none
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
	jobs, err := i.Suites.Jobs(ctx, job.ReqID, job.CIJobs)
	if err != nil {
		return sched.IntegrateResult{}, err
	}
	res, err := stageintegrate.Run(ctx, stageintegrate.Env{Integ: i.Integ, Ops: i.Ops, Repo: i.Repo, Check: i.Check, Mirror: i.Mirror, BodyCheck: i.RunBodyCheck, Derived: i.Derived, Log: i.Log},
		stageintegrate.Request{ReqID: job.ReqID, Title: job.Title, Body: body, BodyAppend: i.BodyAppend, BodyMustMatch: i.BodyMustMatch, BodyCheck: i.BodyCheck, BodyDerive: i.BodyDerive, MigrationDirs: i.MigrationDirs, PR: job.PR, Priority: job.Call.Priority,
			Caller: job.Call.Caller, DeadlinePassed: job.DeadlinePassed, Reruns: job.Reruns, MarkRerun: job.MarkRerun,
			RerunAt: job.RerunAt, ReworkedAt: job.ReworkedAt, Now: job.Now,
			PushedHead: job.PushedHead, PollDue: job.PollDue, SessionRepo: job.SessionRepo, CIJobs: jobs})
	i.logTiming(job.ReqID, res)
	if i.CIObs != nil && res.Event != nil && !res.Event.CIQuota { // D-684: no CI result
		i.CIObs(ctx, job.ReqID, *res.Event)
	}
	return sched.IntegrateResult{PR: res.PR, Head: res.Head, Event: res.Event, Pushed: res.Pushed, Polled: res.Polled}, err
}

// withCoverage is the job's body with the coverage table appended (D-282): one row per
// acceptance item with its tests, the commit that added them and the final verdict,
// read from the requirement branch's history. A branch whose history cannot be read
// sends the body without the table.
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
	Suites     *SuiteRuns // as Integrate.Suites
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
	jobs, err := m.Suites.Jobs(ctx, job.ReqID, job.CIJobs)
	if err != nil {
		return sched.MergeResult{}, err
	}
	res, err := stagemerge.Run(ctx, stagemerge.Env{Ops: m.Ops, Repo: m.Repo, Integ: m.Integ, Mirror: m.Mirror, Guardrails: m.Guardrails, CoAuthor: m.CoAuthor, Check: m.Check, Gate: m.Integ.CheckHead},
		stagemerge.Request{ReqID: job.ReqID, PR: job.PR, Head: job.Head, Priority: job.Call.Priority, Caller: job.Call.Caller,
			LastReviewed: job.LastReviewed, GuardrailApproved: job.GuardrailApproved, Reruns: job.Reruns,
			MarkRerun: job.MarkRerun, DeadlinePassed: job.DeadlinePassed, CIJobs: jobs, Claim: job.Claim,
			Unproven: func(ctx context.Context, head string) (string, error) { return m.Suites.Holds(ctx, job.ReqID, head) }})
	if err == nil && m.Home != "" && res.Event != nil && res.Event.Name == model.EventMerged {
		files, warn := m.queueDeploy(ctx, job.Head)
		res.Warnings = append(res.Warnings, warn...)
		res.Event.Files = files // D-331: what decides complete-at-merge
	}
	return sched.MergeResult{Head: res.Head, Event: res.Event, Warnings: res.Warnings, Open: res.Open}, err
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
