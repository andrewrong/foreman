package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/andrewrong/foreman/internal/app/stages"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/role/intake"
	"github.com/andrewrong/foreman/internal/spec/validate"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/andrewrong/foreman/internal/app/draft"
	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/forge/cache"
	"github.com/andrewrong/foreman/internal/forge/client"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/pipeline/bpexec"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/toolver"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/resource/history"
	"github.com/andrewrong/foreman/internal/resource/meter"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/shorttmp"
	"github.com/andrewrong/foreman/internal/spec/model"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
	stageintegrate "github.com/andrewrong/foreman/internal/stage/integrate"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// ProjectConfig is one project of a daemon that serves several (D-100 ①).
// Config's own project fields describe the first project; Config.More lists
// the rest.
type ProjectConfig struct {
	Name, Remote string
	Repo         ops.Repo
	// RepoPath and DefaultBranch: see Config.
	RepoPath, DefaultBranch string
	TargetBranch            string // D-205
	Share                   int    // D-211
	L0                      [][]string
	L0FullOn                []string
	Profile                 map[string]model.ProfileOverride // D-135
	PRBodyMustMatch         []string
	LocalBind               bool          // access.local_bind (D-103)
	SysvIPC                 bool          // access.sysv_ipc (D-313)
	R1Declared              []string      // access.r1_declared (D-365)
	RectifyUntil            string        // admission.rectify_until (D-323)
	L0MaxProcs              int           // l0_budget.gomaxprocs (CF-12)
	L0Timeout               time.Duration // l0_budget.timeout (CF-12, D-195)
	PRBodyAppend            string
	PRBodyCheck             []string
	Guardrails              []model.Guardrail // H6 list of this project (D-063, D-311)
	CoderContextFiles       []string          // coder.context_files (D-224)
	RequireTerms            bool              // require_terms (D-692)
	SecretScanWaive         string            // secret_scan_waive (D-704)
}

// Project is the wired side of one project: its mirror, integration
// directory and warm cache. Everything the projects share (workers, quota,
// the Gate, the stores) lives on App.
type Project struct {
	ProjectID string
	Repo      ops.Repo
	Mirror    *session.Mirror
	Integ     *integrate.Dir
	CacheDir  string // FOREMAN_HOME/cache/<project>, the warm cache master
	// WarmSrc is the warm-up's own clone of the mirror (D-687): it runs beside the
	// loop, so it must not fetch into or export from Integ, where the stages work.
	WarmSrc *integrate.Dir
	// warmFailed is the head whose warm-up failed; retried once the head moves (atomic: health reads it).
	warmFailed   atomic.Value                                                 // string
	warmRetryAt  atomic.Int64                                                 // unix nanoseconds: warmFailed is eligible again (time limit), 0 never
	owner        *warmOwner                                                   // the daemon's hold on warm-ups (D-687); nil only in tests
	warmFn       func(context.Context, Config, string) (recover.Check, error) // test seam: replaces warm
	checkEnv     stagecheck.Env                                               // the L0 sandbox, for the cache warm-up
	override     map[string]model.ProfileOverride                             // [profile.<lang>] of the project (D-135)
	rectifyUntil string                                                       // admission.rectify_until (D-323)
	leaksWaived  string                                                       // secret_scan_waive, shown in status (D-708)
	try          func(context.Context, []string) (stagecheck.Health, error)   // `foreman l0 try` (D-324); nil only in tests
	rehearsalL0  func(context.Context, string) (stagecheck.Health, error)     // the health check's L0 for the onboarding rehearsal (D-464); nil only in tests
	// health is the D-104 health state; nil only in tests.
	health *failure.Health
	// toolSHA is the default-branch head the tool report was computed at (D-383).
	toolSHA atomic.Value // string
	cache   cacheTrim    // D-385
	l0      [][]string   // this project's l0; the warm-up gets the daemon Config (D-659)
}

// projectConfigs lists every project of cfg, the first one from Config's own
// fields.
func (c Config) projectConfigs() []ProjectConfig {
	first := ProjectConfig{Name: c.Project, Remote: c.Remote, Repo: c.Repo, RepoPath: c.RepoPath, DefaultBranch: c.DefaultBranch, TargetBranch: c.TargetBranch, Share: c.Share,
		L0: c.L0, L0FullOn: c.L0FullOn, Profile: c.Profile, PRBodyMustMatch: c.PRBodyMustMatch, PRBodyAppend: c.PRBodyAppend, CoderContextFiles: c.CoderContextFiles, Guardrails: c.Guardrails, LocalBind: c.LocalBind, SysvIPC: c.SysvIPC, RectifyUntil: c.RectifyUntil, RequireTerms: c.RequireTerms, SecretScanWaive: c.SecretScanWaive, L0MaxProcs: c.L0MaxProcs, L0Timeout: c.L0Timeout}
	return append([]ProjectConfig{first}, c.More...)
}

// ProjectNames lists the names of the projects of cfg, first one first.
func (c Config) ProjectNames() []string {
	var out []string
	for _, p := range c.projectConfigs() {
		out = append(out, p.Name)
	}
	return out
}

// forProject is cfg with its project fields replaced by pc's, so the
// per-project wiring reads one Config as it always did.
func (c Config) forProject(pc ProjectConfig) Config {
	c.peers = nil
	for _, n := range c.ProjectNames() {
		if n != pc.Name {
			c.peers = append(c.peers, n)
		}
	}
	c.Project, c.Remote, c.Repo, c.RepoPath, c.DefaultBranch = pc.Name, pc.Remote, pc.Repo, pc.RepoPath, pc.DefaultBranch
	c.TargetBranch, c.Share = pc.TargetBranch, pc.Share
	c.L0, c.L0FullOn, c.PRBodyMustMatch, c.PRBodyAppend, c.PRBodyCheck, c.LocalBind, c.SysvIPC, c.R1Declared = pc.L0, pc.L0FullOn, pc.PRBodyMustMatch, pc.PRBodyAppend, pc.PRBodyCheck, pc.LocalBind, pc.SysvIPC, pc.R1Declared
	c.Profile = pc.Profile
	c.RectifyUntil, c.RequireTerms, c.SecretScanWaive = pc.RectifyUntil, pc.RequireTerms, pc.SecretScanWaive
	c.L0MaxProcs, c.L0Timeout = pc.L0MaxProcs, pc.L0Timeout
	c.CoderContextFiles = pc.CoderContextFiles
	c.Guardrails = pc.Guardrails
	return c
}

// shared is what every project's stages use alike.
type shared struct {
	launcher   launch.Launcher
	newAdapter func(role api.Role, lease *gate.Lease) (api.Adapter, error)
	runExtra   func(role api.Role, stepID string) map[string]string
	foreman    wsgit.Identity
	session    wsgit.Identity
}

// projectMirror is the mirror of the served project of that name, nil when
// there is none; an empty name is the only project of a single-project run
// (as the scheduler resolves an id without a project).
func (a *App) projectMirror(project string) *session.Mirror {
	if project == "" && len(a.Projects) == 1 {
		return a.Projects[0].Mirror
	}
	for _, p := range a.Projects {
		if p.ProjectID == project {
			return p.Mirror
		}
	}
	return nil
}

func (a *App) wire(ctx context.Context, cfg Config) error {
	a.buildCIKit(cfg)
	a.Meters = meter.NewStore()
	a.wireQuota(ctx, cfg)
	mc := meter.DefaultConfig()
	mc.ModelFloorPct, mc.ModelWarnPct = int64(cfg.ModelQuotaFloorPct), int64(cfg.ModelQuotaWarnPct)
	a.meterCfg = mc
	if cfg.Workers > 0 { // parallel.workers is global: one session slot per worker, whatever the project
		mc.SessionSlots = int64(cfg.Workers)
	}
	a.History = history.New(a.Stores.Global, cfg.Clock)
	a.Watch = &history.Watcher{Hist: a.History, Meters: a.Meters, Config: mc, Clock: cfg.Clock, Tmp: shorttmp.Gauge{Root: shortTmpRoot()}, Stale: cfg.Stale, StaleFile: filepath.Join(cfg.Home, "run", "stale-exe.json")}
	var err error
	if a.Gate, err = NewGate(gate.Options{Clock: cfg.Clock, Config: mc, Meters: a.Meters, Ledger: cfg.Ledger, Recorder: a.History}); err != nil {
		return err
	}
	c := client.New(client.Config{BaseURL: cfg.GitHubBase, Token: cfg.GitHubToken, Meters: a.Meters, Clock: cfg.Clock,
		Cache: cache.New(a.Stores.Global, cfg.Clock, 0)})
	a.Ops = ops.New(ops.Config{Client: c, Gate: a.Gate, Meters: a.Meters, Clock: cfg.Clock})
	if err := a.Ops.EnsureFresh(ctx); err != nil {
		return fmt.Errorf("compose: GitHub rate limit probe: %w", err)
	}
	sh := shared{foreman: foremanGit(), session: cfg.SessionGit}
	if a.Git, err = wsgit.New(wsgit.Config{Home: filepath.Join(cfg.Home, "githome"), Clock: cfg.Clock, Ident: &sh.foreman, Logf: cfg.Logf}); err != nil {
		return err
	}
	a.Engine = state.NewEngine(cfg.Clock, state.Config{Models: cfg.Models, Harness: cfg.Harness, RunsDir: filepath.Join(cfg.Home, "runs"), Deadlines: stateDeadlines(cfg.Deadlines), DefaultFlow: cfg.Pipeline.Flow()})
	a.Engine.SetLog(cfg.Log)
	if sh.launcher, err = newLauncher(cfg); err != nil {
		return err
	}
	if cfg.Harness != "scripted" && cfg.Harness != "claude" {
		return fmt.Errorf("compose: unknown harness %q", cfg.Harness)
	}
	sh.newAdapter = func(role api.Role, lease *gate.Lease) (api.Adapter, error) {
		if cfg.Harness == "claude" {
			return claude.New(lease, claude.Config{CacheTTL: cfg.CacheTTL, Effort: cfg.Effort, ModelEnv: cfg.ModelEnv})
		}
		return scripted.New(lease, scripted.Config{})
	}
	sh.runExtra = func(role api.Role, stepID string) map[string]string {
		p := cfg.Scripts[role]
		if cfg.ScriptFor != nil {
			if q := cfg.ScriptFor(role, stepID); q != "" {
				p = q
			}
		}
		if p != "" {
			return map[string]string{scripted.ExtraScript: p}
		}
		return nil
	}
	a.issues = failure.NewIssueLog(cfg.Home, cfg.Clock)
	a.issues.Log = cfg.Log
	a.log = cfg.Log
	a.breaker = failure.NewBreaker(a.Stores.Global, cfg.Clock, a.issues, failure.Version(), breakerConfig(cfg))
	a.breaker.Logf = failure.LogfOr(cfg.Logf)
	if cleared, err := a.breaker.Load(ctx); err != nil {
		return err
	} else if cleared {
		a.say(io.Discard, "breaker: cleared, the daemon starts with another version or configuration")
	}
	var projects []sched.Project
	for _, pc := range cfg.projectConfigs() {
		noter := a.noterIn
		p, sp, err := a.wireProject(ctx, cfg.forProject(pc), sh)
		if err != nil {
			a.noterIn = noter                // a skipped project lends nothing to the run-note session
			a.skipProject(cfg, pc.Name, err) // D-306
			continue
		}
		a.Projects, projects = append(a.Projects, p), append(projects, sp)
	}
	if len(a.Projects) == 0 {
		return noProjectError(a)
	}
	a.Project = a.Projects[0]
	a.SetRunNoter(a.newHarnessNoter(cfg, sh, *a.noterIn)) // D-206
	a.Sched, err = sched.New(sched.Deps{
		DB: a.Stores.Work, Engine: a.Engine, Clock: cfg.Clock, Gate: a.Gate, Meters: a.Meters,
		Home: cfg.Home, TmpRoot: shortTmpRoot(), WindowTmpApply: cfg.WorktreeSweep.WindowTmpApply, Projects: projects, Procs: stages.LaunchProcs{Limits: cfg.SessionLimits, Clock: cfg.Clock}, Halted: a.holdSessions(cfg), Breaker: func() bool { return a.breaker.Halted() }, QuotaPausedUntil: a.breaker.PausedUntil, Scarce: func() bool { return a.quota != nil && a.quota.Scarce() }, QueuedAlert: cfg.Deadlines.QueuedAlert.D(), Watch: a.runWatch(cfg),
		Usage: a.History, IntakeModel: intakeModel(cfg), Constitution: cfg.Constitution, OnTransition: cfg.OnTransition, Logf: cfg.Logf, Log: cfg.Log,
		Spawn: cfg.SpawnCheck, Models: cfg.Models, BranchHead: stages.BranchHead(a.Stores.Work, a.Git), RemoteHead: stages.RemoteHead(a.Stores.Work, a.projectMirror),
		Accepting: a.accepting, Files: draft.Files(cfg.Home), Poll: pollConfig(cfg.Pipeline),
	})
	if err != nil {
		return err
	}
	life := a.Sched.Drafts().Blueprint()
	life.Release = cmp.Or(cfg.Release, failure.Version()) // D-368
	a.Sched.SetBlueprint((&bpexec.Exec{DB: a.Stores.Work, Clock: cfg.Clock, Life: life, Host: a.Sched.BlueprintHost(), Harness: cfg.Harness, Tier: meter.TierNow(cfg.Clock.Now, a.Meters.ModelWindows), TierStarted: meter.TierStarted, CheckLast: toolver.TitleMarker, MaxTurns: stages.CoderTurns(cfg.SessionMaxTurns), Log: cfg.Log, Sessions: bpexec.NewSessions(filepath.Join(cfg.Home, "bp-sessions", cfg.Project), cfg.Pipeline.Resume())}).Tick)
	if err := a.wireTracked(ctx, cfg); err != nil {
		return err
	}
	a.wireOnboarding(cfg)
	return nil
}

func integrationDir(home, project string) string {
	return filepath.Join(home, "projects", project, "integrate")
}

// warmSrcDir is the warm-up's own integration directory (D-687), beside the
// stages' one, so it goes with the project.
func warmSrcDir(home, project string) string {
	return filepath.Join(home, "projects", project, "warm-integrate")
}

// wireProject opens the mirror and the integration directory of one project
// and builds its stages. cfg is the Config of that project (forProject).
func (a *App) wireProject(ctx context.Context, cfg Config, sh shared) (*Project, sched.Project, error) {
	p := &Project{ProjectID: cfg.Project, Repo: cfg.Repo, CacheDir: filepath.Join(cfg.Home, "cache", cfg.Project)}
	var err error
	mirrorDir := session.MirrorDir(cfg.Home, cfg.Project)
	if _, serr := os.Stat(mirrorDir); serr == nil {
		p.Mirror, err = openMirror(ctx, a.Git, mirrorDir, cfg.Remote)
	} else {
		// The first clone of a private repo needs the credential fetches use.
		p.Mirror, err = session.CloneMirrorWithToken(ctx, a.Git, mirrorDir, cfg.Remote, cfg.GitHubToken)
	}
	if err != nil {
		return nil, sched.Project{}, err
	}
	p.Mirror.UseClock(cfg.Clock) // LastUpdate drives the idle refresh (D-190)
	if err := useTarget(ctx, p.Mirror, cfg.TargetBranch); err != nil {
		return nil, sched.Project{}, err
	}
	integDir := integrationDir(cfg.Home, cfg.Project)
	openDir := func(dir string) (*integrate.Dir, error) {
		if _, serr := os.Stat(dir); serr == nil {
			return integrate.Open(ctx, a.Git, p.Mirror, dir, sh.foreman)
		}
		return integrate.Init(ctx, a.Git, p.Mirror, dir, sh.foreman)
	}
	if p.Integ, err = openDir(integDir); err != nil {
		return nil, sched.Project{}, err
	}
	if p.WarmSrc, err = openDir(warmSrcDir(cfg.Home, cfg.Project)); err != nil {
		return nil, sched.Project{}, err
	}
	// Every push is scanned first (D-126 1); without a guard Push sends nothing.
	p.Integ.UsePushGuard(a.pushGuard(cfg))
	if cfg.GitHubToken != "" {
		// Only foremand pushes (C-08); the token reaches git through the
		// environment of the push process alone.
		if err := p.Integ.UseToken(cfg.GitHubToken); err != nil {
			return nil, sched.Project{}, err
		}
		if err := p.Mirror.UseToken(cfg.GitHubToken); err != nil {
			return nil, sched.Project{}, err
		}
	}
	if err := p.Integ.UseHaltStore(ctx, stages.PushHalts{DB: a.Stores.Global, Project: cfg.Project, Clock: cfg.Clock}); err != nil {
		return nil, sched.Project{}, err
	}
	policyIn, err := layoutPolicy(ctx, cfg, p, integDir)
	if err != nil {
		return nil, sched.Project{}, err
	}
	// L0 runs AI-written code and never gets the model token (C-08).
	sessionIn := policyIn
	if cfg.ModelToken != "" {
		sessionIn.Model = &policy.ModelToken{Name: stages.ModelTokenEnv, Value: cfg.ModelToken}
	}
	if a.noterIn == nil { // the run-note session shares the first project's sandbox inputs (D-206)
		in := sessionIn
		a.noterIn = &in
	}
	merger := stages.ReviewMerger{Integ: p.Integ, Mirror: p.Mirror, Ident: sh.session}
	rules := a.rulesFor(cfg, p)
	p.override, p.l0 = cfg.Profile, cfg.L0
	p.rectifyUntil, p.leaksWaived = cfg.RectifyUntil, cfg.SecretScanWaive
	onLaunch := a.lifecycleOf(cfg.Clock).Launched
	roleStage := stages.Session{Launcher: sh.launcher, Toolchain: cfg.Toolchain, Policy: sessionIn, NewAdapter: sh.newAdapter,
		RunExtra: sh.runExtra, OnLaunch: onLaunch, SecretScanWaived: strings.TrimSpace(cfg.SecretScanWaive) != "", Limits: cfg.SessionLimits, SessionTimeout: cfg.SessionTimeout, MaxTurns: cfg.SessionMaxTurns, Rules: rules}
	baseToolchain := func(ctx context.Context, scratch string) (launch.Toolchain, error) {
		tip, err := stagecheck.DefaultTip(ctx, p.Integ)
		if err != nil {
			return launch.Toolchain{}, err
		}
		return stagecheck.BaseToolchain(ctx, cfg.Toolchain, p.Integ, tip, scratch)
	}
	if cfg.Toolchain == nil {
		baseToolchain = nil
	}
	stage := func(prompt string, finish func(context.Context, ctxmd.Env, sched.SessionJob, ctxmd.Request, ctxmd.Result) (model.Event, error)) stages.Session {
		return stages.Session{Prompt: prompt, Launcher: sh.launcher, Toolchain: cfg.Toolchain, BaseToolchain: baseToolchain, Policy: sessionIn, NewAdapter: sh.newAdapter,
			Integ: p.Integ, RunExtra: sh.runExtra, OnLaunch: onLaunch, Finish: finish, SecretScanWaived: roleStage.SecretScanWaived, Limits: cfg.SessionLimits, SessionTimeout: cfg.SessionTimeout, MaxTurns: cfg.SessionMaxTurns, Rules: rules, ContextFiles: cfg.CoderContextFiles, AttachRoot: draft.AttachRoot(cfg.Home), Shell: cfg.HeadlessShell,
			L0: &stagecheck.ScriptRequest{Commands: cfg.L0, FullOn: cfg.L0FullOn, Profiles: cfg.Profiles, Override: cfg.Profile, Privacy: true, Approved: stages.LiveApprovedImages(cfg.CILive, cfg.Project)}}
	}
	suites := stages.NewSuiteRuns(a.Stores.Global, cfg.Home, cfg.Project, cfg.Clock, cfg.Logf, suiteSettings(cfg, cfg.projectConfigs()[0]), cfg.Profiles, cfg.Profile, cfg.L0, cfg.L0FullOn, cfg.LocalBind, cfg.SysvIPC)
	suites.Mirror, suites.Integ = p.Mirror, p.Integ
	if cfg.CILive != nil {
		suites.Rows = func() []schema.CICheck { return cfg.CILive(cfg.Project).CI }
	}
	check := stages.Check{Suites: suites, CI: a.Ops, Repo: cfg.Repo, Proof: a.gateProof(cfg), Integ: p.Integ, Mirror: p.Mirror, Ident: sh.session, TermsPath: TermsPath(cfg.Home), ProjectTerms: ProjectTermsPath(cfg.Home, cfg.Project), OwnSecrets: cfg.OwnSecrets(), Warn: advisoryLogf(cfg), Approved: stages.LiveApprovedImages(cfg.CILive, cfg.Project), Launcher: sh.launcher, Toolchain: cfg.Toolchain, Policy: policyIn, Forbidden: cfg.Forbidden,
		L0: cfg.L0, L0FullOn: cfg.L0FullOn, L0Timeout: cfg.L0Timeout, Clock: cfg.Clock, Profiles: cfg.Profiles, Override: cfg.Profile}
	p.checkEnv = check.Env()
	p.try = newTryRunner(cfg.Home, cfg.Project, p, check)
	p.rehearsalL0 = healthRunnerAt(cfg.Home, cfg.Project, p, check, rehearsalRunID, rehearsalRunLang)
	p.health = &failure.Health{DB: a.Stores.Global, Clock: cfg.Clock, Project: cfg.Project, Config: healthConfigFor(cfg, cfg.projectConfigs()[0]),
		Head: p.readyHead, Run: healthRunnerAt(cfg.Home, cfg.Project, p, check, healthRunID, ""), Enabled: len(cfg.L0) > 0, Issues: a.issues}
	onEnv := func() { a.breaker.EnvFailure(cfg.Project) }
	p.health.OnEnv = onEnv
	p.health.Toolchain = p.toolchainAt
	broken := &failure.BrokenBase{Global: a.Stores.Global, Clock: cfg.Clock, Home: cfg.Home, Project: cfg.Project, Logf: cfg.Logf,
		Main: func(ctx context.Context, text string) error { return a.addMainNote(ctx, cfg.Clock, text) }} // D-682
	p.health.Broken = broken
	pre := failure.Preflight{Work: a.Stores.Work, Clock: cfg.Clock, Project: cfg.Project}
	p.health.OnFail = func(ctx context.Context, rec failure.HealthRecord) {
		if err := pre.Report(ctx, rec); err != nil {
			failure.LogfOr(cfg.Logf)("preflight %s: report: %v", cfg.Project, err)
		}
	}
	check.Routing = failure.Routing{Project: cfg.Project, Healthy: p.health.PassedAt, Issues: a.issues, OnEnv: onEnv, Broken: broken}
	a.Ops.OnBaseRed(cfg.Repo, failure.BaseRedHook(a.Ops, cfg.Repo, cfg.Project, func() *lifecycle.Drafts {
		if a.Sched == nil {
			return nil
		}
		return a.Sched.Drafts()
	}))
	if err := p.health.Load(ctx); err != nil {
		return nil, sched.Project{}, err
	}
	localEnv := validate.L0Env(cfg.L0)
	localEnv.TextCheck = draft.TextCheck(cfg.Home, cfg.Project)
	localEnv.PrivacyCheck = draft.PrivacyCheck(cfg.Home, cfg.Project)
	localEnv.SampleCheck = draft.SampleCheck(draft.HomeJudge(cfg.Home, cfg.Project))
	localEnv.Workflows = func() (map[string]string, error) { return p.Mirror.WorkflowFiles(context.Background()) }
	return p, sched.Project{
		Name:         cfg.Project,
		LocalEnv:     localEnv,
		ProgramProbe: newProgramProbe(cfg.Home, cfg.Project, p, check, cfg.ToolReport),
		Share:        cfg.Share,
		CodeOpen:     p.health.Open,
		Slots:        sched.Slots{REST: client.ResREST, Write: client.ResWrite, Merge: stages.MergeSlot(cfg.Repo)},
		Forge:        stages.Forge{Ops: a.Ops, Repo: cfg.Repo, Integ: p.Integ},
		Workspace:    stages.Workspace{Git: a.Git, Mirror: p.Mirror, Integ: p.Integ, Ident: sh.session, Guardrails: cfg.Guardrails},
		Code:         failure.AuthWatch{SessionStage: stage(ctxmd.CoderPrompt(), a.recordWaivers(cfg, stages.CodeFinish)), Project: cfg.Project, B: a.breaker},
		Review:       failure.AuthWatch{SessionStage: reviewStage(stage(ctxmd.ReviewerPrompt(), merger.Finish), cfg.ReviewMaxTurns), Project: cfg.Project, B: a.breaker},
		Intake:       failure.AuthWatch{SessionStage: stages.NewIntake(roleStage, localEnv), Project: cfg.Project, B: a.breaker},
		Check:        check,
		Integrate: stages.Integrate{Suites: suites, Integ: p.Integ, Mirror: p.Mirror, Ops: a.Ops, Repo: cfg.Repo, BodyAppend: cfg.PRBodyAppend, BodyMustMatch: cfg.PRBodyMustMatch, BodyCheck: cfg.PRBodyCheck, Derived: &stageintegrate.DeriveCache{}, RunBodyCheck: check.Env().BodyChecker(filepath.Join(filepath.Dir(p.Integ.Path), "bodycheck")), Live: cfg.PRLive, Project: cfg.Project, Log: cfg.Log, CIObs: a.ciObserve(cfg, p),
			Check: a.textChecker(cfg)},
		Served:   func() bool { return a.Onboard.Served(cfg.Project) },
		Unserved: func() string { return a.Onboard.Unserved(cfg.Project) },
		Held:     func() bool { return a.Onboard.ListsBroken(cfg.Project) },
		Cleanup:  stages.Cleaner{Ops: a.Ops, Project: cfg.Project, Repo: cfg.Repo, SessionsDir: filepath.Join(cfg.Home, "projects", cfg.Project, "sessions"), CacheDir: filepath.Join(cfg.Home, "cache", cfg.Project), Integ: p.Integ, Mirror: p.Mirror},
		Merge: stages.Merge{Suites: suites, Ops: a.Ops, Repo: cfg.Repo, Integ: p.Integ, Mirror: p.Mirror, Guardrails: cfg.Guardrails, CoAuthor: sh.session, Home: cfg.Home,
			Check: a.textChecker(cfg)},
	}, nil
}

// layoutPolicy creates the layout directories the policy lists (it refuses a
// path that does not exist, D-081 ②; access.yaml layout) and returns the
// run-independent policy inputs.
func layoutPolicy(ctx context.Context, cfg Config, p *Project, integDir string) (policy.Inputs, error) {
	defBranch, err := p.Mirror.DefaultBranch(ctx)
	if err != nil {
		return policy.Inputs{}, err
	}
	if cfg.DefaultBranch != "" && cfg.DefaultBranch != defBranch {
		return policy.Inputs{}, fmt.Errorf("compose: config default_branch %q, mirror default branch %q", cfg.DefaultBranch, defBranch)
	}
	for _, d := range []string{"db", "logs", "runs-failed", "config", "inbox", "windows", filepath.Join("cache", cfg.Project)} {
		if err := os.MkdirAll(filepath.Join(cfg.Home, d), 0o700); err != nil {
			return policy.Inputs{}, err
		}
	}
	return sessionPolicy(cfg, integDir, p.Mirror.Dir, defBranch), nil
}

// sessionPolicy is the run-independent sandbox policy of sessions and of L0.
// denyWrite lists subdirectories of the home, never the home itself
// (sessions/ and runs/ live inside it): access.yaml layout. L0 runs
// AI-written code in a throwaway checkout under the Run's directory, so the
// deny-write list is the session's own, integrate/ included: it must not be
// able to alter the directory foremand runs its VCS in. With several projects
// the mirror and integration directory of every other project are denied too:
// a session of one project must not alter another's. windows/ is closed to
// reading too: it holds the windows' private documents (D-686).
func sessionPolicy(cfg Config, integDir, mirrorDir, defaultBranch string) policy.Inputs {
	deny := []string{filepath.Join(cfg.Home, "db"), filepath.Join(cfg.Home, "logs"), filepath.Join(cfg.Home, "runs-failed"), filepath.Join(cfg.Home, "config"), lifecycle.InboxDir(cfg.Home),
		filepath.Join(cfg.Home, "projects", cfg.Project, "repo.git"), integDir}
	for _, o := range cfg.peers {
		deny = append(deny, filepath.Join(cfg.Home, "projects", o, "repo.git"), integrationDir(cfg.Home, o))
	}
	// A project skipped at start-up (D-306) may have no warm-up directory yet,
	// and the policy refuses a path that does not exist.
	for _, name := range append([]string{cfg.Project}, cfg.peers...) {
		if _, err := os.Stat(warmSrcDir(cfg.Home, name)); err == nil {
			deny = append(deny, warmSrcDir(cfg.Home, name))
		}
	}
	windows := filepath.Join(cfg.Home, "windows")
	deny = append(append(deny, windows), cfg.ProdSecretDirs...)
	return policy.Inputs{
		DenyRead:   append([]string{windows}, cfg.ProdSecretDirs...),
		MirrorRepo: mirrorDir, ReadPaths: cfg.ReadPaths, HeadlessShell: cfg.HeadlessShell, DenyRoots: cfg.DenyRoots, OwnerHome: cfg.OwnerHome,
		SessionGit:      policy.SessionGit{Name: cfg.SessionGit.Name, Email: cfg.SessionGit.Email, DefaultBranch: defaultBranch},
		DenyWrite:       deny,
		ProjectCacheDir: filepath.Join(cfg.Home, "cache", cfg.Project),
		Path:            cfg.Path,
		Mise:            cfg.Mise, // D-381
		GoFlags:         policy.DefaultGoFlags,
		GoMaxProcs:      cfg.L0MaxProcs,                                                // CF-12: sessions and L0 share the project's CPU budget
		Families:        policy.AllFamilies(),                                          // access.yaml R0: package hosts, always granted
		LocalBind:       cfg.LocalBind,                                                 // D-103
		SysvIPC:         cfg.SysvIPC,                                                   // D-313
		ExtraHosts:      cfg.R1Declared,                                                // D-365: access.yaml R1 declared hosts
		LangCaches:      model.LangCaches(cfg.Profiles), Machine: policy.SystemMachine, // D-614: CPU share follows load
	}
}

// healthConfigFor is the health identity of project pc under cfg: its own
// settings plus the sandbox runtime L0 runs in (D-314). Values only, no files
// are read; srt_sysv_path counts for a project that opted into SysV IPC.
func healthConfigFor(cfg Config, pc ProjectConfig) string {
	return failure.HealthConfig(pc.L0, pc.LocalBind, pc.SysvIPC, cfg.Profiles, pc.Profile, suiteSettings(cfg, pc))
}

// suiteSettings is the sandbox part of that identity: a suite pass depends on it
// and on the settings, not on the foreman version (D-731).
func suiteSettings(cfg Config, pc ProjectConfig) string {
	sb := []string{"nodeorder=project-first", "node=" + cfg.NodeDir, "srt=" + cfg.SrtPath, "path=" + cfg.Path, "r1=" + strings.Join(pc.R1Declared, ",")} // D-365: the allowlist is part of what L0 ran under; D-532: nodeorder marks the PATH order (the project toolchain before node_dir), so verdicts from the old order are rechecked
	if pc.SysvIPC {
		sb = append(sb, "srt_sysv="+cfg.SrtSysvPath)
	}
	return strings.Join(sb, "\x00")
}

// breakerConfig is the identity of the settings of every project.
func breakerConfig(cfg Config) string {
	var parts []string
	for _, pc := range cfg.projectConfigs() {
		parts = append(parts, pc.Name+"="+healthConfigFor(cfg, pc))
	}
	slices.Sort(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, ";")))
	return hex.EncodeToString(sum[:8])
}

// stateDeadlines maps the deadlines.* configuration (D-153) onto the engine's
// durations; a zero value (no configuration, tests) keeps the engine defaults.
func stateDeadlines(d schema.Deadlines) state.Deadlines {
	out := state.Deadlines{Queued: d.QueuedAlert.D(), AskReminder: d.AskReminder.D(), Parked: d.ParkedReminder.D()}
	if ladder, err := d.InfraLadder(); err == nil && d.InfraBackoff != "" {
		out.Infra = ladder
	}
	return out
}

// reviewStage gives the reviewer its own turn budget (D-155); zero keeps the
// session default.
func reviewStage(s stages.Session, maxTurns int) stages.Session {
	if maxTurns > 0 {
		s.MaxTurns = maxTurns
	}
	return s
}

// recordWaivers wraps the coder finish so waived L0 scripts are counted (D-224 3).
func (a *App) recordWaivers(cfg Config, finish func(context.Context, ctxmd.Env, sched.SessionJob, ctxmd.Request, ctxmd.Result) (model.Event, error)) func(context.Context, ctxmd.Env, sched.SessionJob, ctxmd.Request, ctxmd.Result) (model.Event, error) {
	if a.Stores == nil {
		return finish
	}
	return stages.RecordWaivers(a.Stores.Work, cfg.Clock.Now, finish)
}

// pollConfig maps pipeline.poll_* onto the scheduler's poll throttle (CF-11, D-362).
func pollConfig(p *schema.Pipeline) sched.PollConfig {
	i, s, a := p.Polls()
	return sched.PollConfig{Interval: i, SlowInterval: s, SlowAfter: a}
}

// intakeModel is sched.Deps.IntakeModel: the configured model of the role,
// Opus once the draft is size l (PI-3).
func intakeModel(cfg Config) func(model.Size) string {
	configured := cfg.Models["intake"]
	if configured == "" {
		configured = "sonnet" // skills.yaml: the default of the role
	}
	return func(size model.Size) string { return intake.ModelFor(configured, size) }
}
