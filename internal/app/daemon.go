package app

import (
	"context"
	"errors"
	"fmt"
	"github.com/andrewrong/foreman/internal/app/stages"
	"github.com/andrewrong/foreman/internal/ops/window"
	"github.com/andrewrong/foreman/internal/procid"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app/logging"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/revision"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/harness/agy"
	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/resource/ledger"
	"github.com/andrewrong/foreman/internal/resource/meter"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/secrets"
	"github.com/andrewrong/foreman/internal/spec/model"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
)

// githubTokenName is the secret file foreman.github.token in secrets_dir (D-026).
const githubTokenName = "github.token"

// modelTokenName is the secret file foreman.claude.token in secrets_dir: the
// harness credential model sessions get (C-08, D-026).
const modelTokenName = "claude.token"

// configFromFiles maps the validated configuration onto Compose's Config.
// Every value comes from the files: nothing is defaulted here (D-074). The daemon
// serves every project file of config/projects/ (D-100); none is refused.
func configFromFiles(home, ownerHome string, eff *schema.Effective) (Config, error) {
	// A role the flow dispatches with a model must resolve to one, or the start
	// is refused instead of the run failing at dispatch with "model required" (D-259).
	for _, st := range blueprint.Stages() {
		if st.Model && eff.Models()[st.Role] == "" {
			return Config{}, fmt.Errorf("config/%s: role %q (stage %s) resolves to no model", schema.RolesFile, st.Role, st.Name)
		}
	}
	names := make([]string, 0, len(eff.Projects))
	for n := range eff.Projects {
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return Config{}, fmt.Errorf("config/%s: no project file", schema.ProjectsDir)
	}
	var projects []ProjectConfig
	var tracked []TrackedConfig
	for _, n := range names {
		p := eff.Projects[n]
		if p.TrackingOnly { // D-124 ②: never served by the scheduler, only read
			tracked = append(tracked, TrackedConfig{Name: p.Name, Remote: "https://github.com/" + p.GitHubRepo + ".git", Branch: p.TrackedBranch, Repo: trackedRepo(p.GitHubRepo)})
			continue
		}
		owner, repo, ok := strings.Cut(p.GitHubRepo, "/")
		if !ok || owner == "" || repo == "" {
			return Config{}, fmt.Errorf("config/%s/%s.toml: github_repo %q is not owner/name", schema.ProjectsDir, p.Name, p.GitHubRepo)
		}
		if p.Access.SysvIPC && eff.Runtime.Sandbox.SrtSysvPath == "" {
			return Config{}, fmt.Errorf("config/%s/%s.toml: access.sysv_ipc is set but runtime.toml sandbox.srt_sysv_path is not (D-313)", schema.ProjectsDir, p.Name)
		}
		guardrails, err := ProjectGuardrails(p)
		if err != nil {
			return Config{}, err
		}
		projects = append(projects, ProjectConfig{Name: p.Name, Guardrails: guardrails,
			// The mirror clones the GitHub remote; repo_path is the owner's own
			// checkout, which foremand never touches (D-050).
			Remote: "https://github.com/" + p.GitHubRepo + ".git", Repo: ops.Repo{Owner: owner, Name: repo},
			RequireTerms: p.RequireTerms, SecretScanWaive: p.SecretScanWaive, RepoPath: p.RepoPath, DefaultBranch: p.DefaultBranch, TargetBranch: p.TargetBranch, Share: p.Share,
			L0: p.L0, L0FullOn: p.L0FullOn, Profile: schema.ProfileOverrides(p), PRBodyMustMatch: p.PR.BodyMustMatch, PRBodyAppend: p.PR.BodyAppend, CoderContextFiles: p.Coder.ContextFiles, PRBodyCheck: p.PR.BodyCheck, LocalBind: p.Access.LocalBind, SysvIPC: p.Access.SysvIPC, R1Declared: p.Access.R1Declared, RectifyUntil: p.Admission.RectifyUntil, L0MaxProcs: p.L0Budget.GoMaxProcs, L0Timeout: p.L0Budget.Timeout.D()})
	}
	if len(projects) == 0 {
		return Config{}, fmt.Errorf("config/%s: every project is tracking_only; at least one must be served", schema.ProjectsDir)
	}
	if err := schema.CheckHeadlessShell(eff.Runtime.Sandbox.HeadlessShell); err != nil {
		return Config{}, err
	}
	profiles, err := schema.LoadEmbedded()
	if err != nil {
		return Config{}, fmt.Errorf("profiles: %w", err)
	}
	rt := eff.Runtime
	first := projects[0]
	return Config{
		Home: home, Project: first.Name, RequireTerms: first.RequireTerms, SecretScanWaive: first.SecretScanWaive, Remote: first.Remote, Repo: first.Repo,
		RepoPath: first.RepoPath, DefaultBranch: first.DefaultBranch, TargetBranch: first.TargetBranch, Share: first.Share,
		L0: first.L0, L0FullOn: first.L0FullOn, Profile: first.Profile, Profiles: profiles, PRBodyMustMatch: first.PRBodyMustMatch, PRBodyAppend: first.PRBodyAppend, CoderContextFiles: first.CoderContextFiles, PRBodyCheck: first.PRBodyCheck, LocalBind: first.LocalBind, SysvIPC: first.SysvIPC, R1Declared: first.R1Declared, RectifyUntil: first.RectifyUntil, L0MaxProcs: first.L0MaxProcs, L0Timeout: first.L0Timeout, Guardrails: first.Guardrails, More: projects[1:],
		Tracked: tracked, CacheTTL: eff.CacheTTLs(), Effort: eff.Efforts(), ModelEnv: rt.Models.Env(),
		Clock: clock.Real(), BrowserPath: os.Getenv("FOREMAN_BROWSER"), BrowserCache: userCache(), Harness: "claude", Models: eff.Models(),
		SrtPath: rt.Sandbox.SrtPath, SrtSysvPath: rt.Sandbox.SrtSysvPath, NodeDir: rt.Sandbox.NodeDir,
		SessionLimits: launch.Limits{Nice: rt.Sandbox.SessionNice, CPUPercent: rt.Sandbox.CPUWatchPercent, CPUAfter: rt.Sandbox.CPUWatchAfter.D()},
		ReadPaths:     rt.Sandbox.ReadPaths, HeadlessShell: rt.Sandbox.HeadlessShell, DenyRoots: rt.Sandbox.DenyRoots, OwnerHome: ownerHome,
		SessionGit:     wsgit.Identity{Name: rt.SessionGit.Name, Email: rt.SessionGit.Email},
		ReviewMaxTurns: eff.Roles["reviewer"].MaxTurns, Run: rt.Run, CacheCapBytes: int64(rt.Resources.CacheMaxGiB) << 30, Deadlines: rt.Deadlines, Pipeline: &rt.Pipeline, WorktreeSweep: rt.Sweep, PrivacyReview: rt.PrivacyReview, Jobs: rt.Jobs, SecretsDir: rt.SecretsDir, TmpRoot: rt.TmpRoot, ProdSecretDirs: schema.ProdSecretDirs(eff.Projects, rt.SecretsDir), LoopbackAddrs: schema.LoopbackAddrs(eff), Workers: rt.Parallel.Workers, ModelQuotaFloorPct: rt.Resources.QuotaFloorPercent, ModelQuotaWarnPct: rt.Resources.QuotaWarnPercent, Notify: eff.Notify, LiveNoDeploy: liveNoDeploy(eff),
		Path: withMiseDir(wsgit.SystemPath()), Mise: miseData(), Ledger: ledger.New(),
		Toolchain: launch.Mise{EmptyConfig: filepath.Join(home, "githome", "mise", "config.toml"), ToolEnv: model.ToolEnv(profiles)},
	}, nil
}

// DefaultLockWait is how long the daemon waits for a previous foremand to
// release the home lock when --lock-wait is not given.
const DefaultLockWait = 60 * time.Second

// DefaultTick is the scheduler period when --tick is not given. The spec does
// not fix it; sessions run for minutes, so a few seconds is prompt enough.
const DefaultTick = 5 * time.Second

// RunDaemon is `foreman daemon`: it loads and validates the configuration,
// checks that the harness is on PATH, and only then touches the database and
// the network (Compose). Any missing owner key refuses the start with one line
// per key (D-074). Returns the exit code.
func RunDaemon(ctx context.Context, home string, tick, lockWait time.Duration, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		for _, l := range strings.Split(strings.TrimSpace(err.Error()), "\n") {
			fmt.Fprintf(stderr, "foreman daemon: %s\n", strings.TrimSpace(l))
		}
		return 1
	}
	if home == "" {
		return fail(errors.New("FOREMAN_HOME is not set"))
	}
	eff, err := schema.Load(home)
	if err != nil {
		return fail(err)
	}
	ownerHome, err := os.UserHomeDir()
	if err != nil {
		return fail(err)
	}
	cfg, err := configFromFiles(home, ownerHome, eff)
	if err != nil {
		return fail(err)
	}
	if _, err := claude.Locate(); err != nil { // D-084
		return fail(err)
	}
	tok, err := secrets.Read(cfg.SecretsDir, githubTokenName, secrets.Token)
	if err != nil {
		return fail(err)
	}
	cfg.GitHubToken = tok.Reveal()
	mtok, err := secrets.Read(cfg.SecretsDir, modelTokenName, secrets.Token)
	if err != nil {
		return fail(err)
	}
	cfg.ModelToken = mtok.Reveal()
	log, closeLog, err := logging.NewLogger(home, stdout, cfg.Clock)
	if err != nil {
		return fail(err)
	}
	defer closeLog.Close()
	cfg.Log = log
	logging.RaiseFileLimit(log)
	logMiseDir(log)
	logMiseData(log, cfg.Mise)
	cfg.ToolReport = policy.NewToolReport(log)
	cfg.LockWait = lockWait
	var rl *revision.Reloader // created once the database is open; PR keys follow the files (D-161)
	cfg.PRLive = func(p string) schema.PR {
		if rl == nil {
			return eff.Projects[p].PR
		}
		return rl.PR(p)
	}
	cfg.CILive = func(p string) schema.Project {
		if rl == nil {
			return eff.Projects[p]
		}
		return rl.Current().Projects[p]
	}
	cfg.NotifyLive = func() schema.Notify {
		if rl == nil {
			return eff.Notify
		}
		return rl.Current().Notify
	}
	cfg.Logf = func(format string, args ...any) { log.Warn(fmt.Sprintf(format, args...)) }
	cfg.WarmAsync, cfg.OnboardAsync = true, true // D-241, D-364
	cfg.Stale = procid.StaleExecutables
	app, err := Compose(ctx, cfg)
	if err != nil {
		return fail(err)
	}
	defer app.Close()
	notify, nc, err := app.SetupNotify(cfg)
	if err != nil {
		return fail(err)
	}
	rl, err = revision.NewReloader(ctx, revision.New(app.Stores.Global, home, cfg.Clock), eff, func(text string) {
		log.Info(text)
		if notify != nil {
			_ = notify.SendText(ctx, text)
		}
	})
	if err != nil {
		return fail(err)
	}
	rl.SetLogf(func(format string, args ...any) { log.Warn(fmt.Sprintf(format, args...)) })
	app.attachAlerts(notify)
	app.attachQuotaNotice(notify)
	app.AttachCIKit(notify)
	if app.Digest, err = app.SetupDigest(cfg, notify); err != nil {
		return fail(err)
	}
	app.Startup = append(app.Startup, nc)
	logging.Checks(ctx, log, app.Startup)
	apiLn, err := server.Listen(home)
	if err != nil {
		return fail(err)
	}
	// Serve returns once ctx (below) is done; the API goes down with the loop.
	// Its failure is reported, but never stops the daemon (status is a view).
	apiDone := make(chan struct{})
	defer func() { <-apiDone }()
	svcLn, err := server.ListenService(eff.Runtime.API.Listen)
	if err != nil {
		_ = apiLn.Close()
		return fail(err)
	}
	src := app.StatusViews(cfg, home)
	src.Resume, src.Cancel, src.Answer, src.Asks, src.ResumeAll = app.Resume, app.Cancel, app.Answer, app.Asks, app.ResumeAll
	src.WebOp = app.WebOpHook(cfg.Clock)
	src.SyncNow = func(c context.Context, source string) server.SyncNowReply { return app.SyncNow(c, cfg.Clock, source) }
	src.Onboard, src.Rehearse, src.L0Try = app.OnboardCommand, app.OnboardRehearse, app.L0Try
	src.ReqAdd, src.ReqAfter, src.ReqPriority, src.Tracking = app.AddRequirement, app.ReqAfter, app.ReqPriority, app.TrackingProjects
	src.Keeper, src.Lifecycle, src.Config = app.keeperHooks(notify, home, cfg.Clock), app.LifecycleHooks(cfg.Clock), rl.StatusLines
	src.Prod = app.ProdHooks(cfg, func(name string) (*schema.Project, bool) {
		p, ok := rl.Current().Projects[name]
		return &p, ok
	})
	src.Notes = app.NoteHooks(notify, cfg.Clock)
	// D-497: the web Pipeline page links to the PR; only the URL is built here.
	src.Repo = func(name string) string { return rl.Current().Projects[name].GitHubRepo }
	src.WindowNote = WindowNote(home)                                  // D-421
	src.Quota, src.Logf = app.QuotaHook(cfg.Clock, cfg.Logf), cfg.Logf // D-521, D-527
	src.Tier = meter.TierCommand(app.Stores.Work, cfg.Clock.Now, app.Meters.ModelWindows)
	agyCLI := agy.Consult{Command: eff.Runtime.Window.AgyCommand, Home: eff.Runtime.Window.AgyHome}
	src.WindowCap = WindowCap(cfg, eff.Runtime.Window, func(name string) (schema.Project, bool) {
		p, ok := rl.Current().Projects[name]
		return p, ok
	}, log) // D-426, D-711
	tools := app.UseTools(cfg.Clock, home, eff.Runtime.Tools.PostInstall, cfg.Logf) // D-559
	src.Tools, src.ToolsLine, src.ToolVersions = tools.Command, tools.StatusLine, tools.Matrix
	agyUsage := app.UseAgyUsage(agyCLI, cfg.Clock, cfg.Logf) // D-521
	// The first signal ends the loop; stop() then restores the default
	// action, so a second one kills the process at once.
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	go func() { <-ctx.Done(); stop() }()
	defer stop()
	waitNotify := notify.Start(ctx)
	defer func() { stop(); waitNotify() }() // the loop below may return before ctx is done
	go func() {
		defer close(apiDone)
		if err := server.Serve(ctx, apiLn, src.Handler()); err != nil {
			log.Error(fmt.Sprintf("api: %v", err))
		}
	}()
	// The loopback listener keeper talks to (D-140): /health and /lifecycle/*
	// only. Like the socket it goes down with the loop and never stops it.
	svcDone := make(chan struct{})
	defer func() { <-svcDone }()
	go func() {
		defer close(svcDone)
		if err := server.Serve(ctx, svcLn, src.ServiceHandler()); err != nil {
			log.Error(fmt.Sprintf("service api: %v", err))
		}
	}()
	if err := app.Serve(ctx, cfg, LoopOptions{Tick: tick, Out: io.Discard, OnTick: func(bool, error) { rl.Tick(ctx); agyUsage.Request(ctx) }}); err != nil {
		return fail(err)
	}
	return 0
}

// trackedRepo is owner/name of a tracking-only project's github_repo; an
// invalid value gives a zero Repo, which the OB-7 check then fails on.
func trackedRepo(githubRepo string) ops.Repo {
	owner, name, _ := strings.Cut(githubRepo, "/")
	return ops.Repo{Owner: owner, Name: name}
}

// userCache is the user cache dir that holds Playwright's browsers (D-503);
// empty when the platform has none.
func userCache() string {
	d, _ := os.UserCacheDir()
	return d
}

// StatusViews is what `foreman status` reads of this App, as the daemon serves
// it; the daemon adds the commands.
func (a *App) StatusViews(cfg Config, home string) server.Source {
	return server.Source{Work: a.Stores.Work, Clock: cfg.Clock, Home: home, Alive: stages.ProcAlive,
		Startup: a.StartupLines, Health: a.HealthLines, Issues: a.IssueLines, Caches: a.CacheLines,
		Gates:     a.GateLines,
		Privacy:   func() []string { return a.Privacy.Lines(a.Stores.Global) },
		Checkouts: func() []string { return window.CheckoutLines(home) }, Resources: a.ResourceStatus,
		Jobs: func() []string { return a.jobs.Lines(a.Stores.Global) }, Breaker: a.breaker.Reason, QuotaPause: a.breaker.PausedUntil, OnboardLines: a.OnboardLines}
}
