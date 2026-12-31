// Package app is the composition root: it wires the concrete stages, stores,
// forge and harness into one daemon and runs its resident loop (D-093).
package app

import (
	"context"
	"errors"
	"fmt"
	"github.com/andrewrong/foreman/internal/app/rehearse"
	"github.com/andrewrong/foreman/internal/app/stages"
	"github.com/andrewrong/foreman/internal/app/toolwire"
	"github.com/andrewrong/foreman/internal/ops/jobs"
	"github.com/andrewrong/foreman/internal/ops/privreview"
	"github.com/andrewrong/foreman/internal/ops/window"
	"github.com/andrewrong/foreman/internal/procid"
	"github.com/andrewrong/foreman/internal/shorttmp"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/app/volume"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/pipeline/cikit"
	"github.com/andrewrong/foreman/internal/pipeline/onboard"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/report/digest"
	"github.com/andrewrong/foreman/internal/report/runrecord"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/resource/history"
	"github.com/andrewrong/foreman/internal/resource/ledger"
	"github.com/andrewrong/foreman/internal/resource/meter"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/spec/model"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// Config is what Compose wires together. Anything the daemon will later read
// from config files and secrets is a plain field here.
type Config struct {
	Home    string // FOREMAN_HOME, absolute and short
	Project string
	Remote  string // clone URL or path of the project's remote
	Repo    ops.Repo
	// RepoPath and DefaultBranch are the project's repo_path and
	// default_branch (CF-01). RepoPath is the owner's checkout, which foremand
	// never touches; DefaultBranch, when set, must match the mirror's.
	RepoPath, DefaultBranch string
	// TargetBranch is target_branch (D-205): the PR base, the conflict parent and
	// the requirement branch start point; empty means the mirror default branch.
	TargetBranch string
	// Share is the project's weight in the dispatch across projects (D-211).
	Share int

	GitHubBase  string // API base URL; empty means api.github.com
	GitHubToken string // read by the secrets module in the daemon (D-026)
	// ModelToken is the harness credential (C-08): it reaches model sessions
	// only, never L0. Empty means the session has no model credential.
	ModelToken string
	// SessionTimeout and SessionMaxTurns bound one model session (PP-5);
	// zero means the stage defaults.
	SessionTimeout  time.Duration
	SessionMaxTurns int
	// ReviewMaxTurns bounds a reviewer session (role.reviewer.max_turns, D-155);
	// zero means SessionMaxTurns.
	ReviewMaxTurns             int
	CacheTTL, Effort, ModelEnv map[string]string    // role -> cache_ttl, effort (D-162); ModelEnv: [models] as ANTHROPIC_DEFAULT_*_MODEL (D-582)
	Run                        schema.Run           // run.* (D-141)
	CacheCapBytes              int64                // resources.cache_max_gib in bytes: cap of one project's warm Go cache; 0 means the default (D-385)
	Deadlines                  schema.Deadlines     // deadlines.* (D-153)
	Pipeline                   *schema.Pipeline     // pipeline.*; nil means the defaults (D-232)
	WorktreeSweep              schema.WorktreeSweep // worktree_sweep.*: periodic stale worktree sweep; no repos = off (D-450)
	PrivacyReview              schema.PrivacyReview // privacy_review.*: daily privacy review; no program = off (D-660)
	Jobs                       []schema.Job         // [[jobs]] (D-693)

	Clock clock.Clock
	// DockerExec runs docker for foreman prod log of a container service
	// (D-432); nil runs the real binary.
	DockerExec func(ctx context.Context, name string, args ...string) ([]byte, error)
	// BrowserPath and BrowserCache locate the headless browser of foreman prod
	// shot (D-503): an explicit binary, else the Playwright cache under
	// BrowserCache (the user cache dir when empty), else PATH.
	BrowserPath, BrowserCache string
	// Release names the running build to fault hand-offs; empty means the build's own version (D-368).
	Release string
	// LockWait is how long Compose retries the FOREMAN_HOME lock when
	// another foremand still holds it (a restart); zero fails at once.
	LockWait time.Duration
	// SrtPath is the sandbox runtime. Empty runs scripted sessions and L0
	// commands directly (pass-through) and refuses the claude adapter.
	SrtPath string
	// SessionLimits are the resource limits of a session tree: nice and the
	// CPU watchdog (sandbox.session_nice, cpu_watch_*; D-443). Zero sets none.
	SessionLimits launch.Limits
	// SrtSysvPath is sandbox.srt_sysv_path (D-313): the srt build that
	// projects with SysvIPC run under.
	SrtSysvPath string
	// NodeDir is the real node directory srt starts with (sandbox.node_dir).
	NodeDir string
	// ReadPaths and DenyRoots are sandbox.read_paths and sandbox.deny_roots
	// (D-080, D-081); OwnerHome is added to the deny roots by the policy.
	ReadPaths, DenyRoots []string
	// HeadlessShell is sandbox.headless_shell (D-524): the browser sessions
	// render pages with; "" turns the feature off.
	HeadlessShell string
	OwnerHome     string
	// Toolchain resolves a session repo's mise.toml (D-085); nil means system
	// tools only (scripted tests).
	Toolchain launch.ToolchainSource
	// WarmAsync warms the project caches in the background instead of inside Compose (D-241).
	WarmAsync bool
	// OnboardAsync leaves the first onboarding pass to the loop's background
	// re-check instead of running it inside Compose (D-364): the daemon binds
	// /health first, and a project is served once its own check has passed.
	OnboardAsync bool
	// Environ supplies the proxy/TLS variables forwarded to the cache warm-up
	// (nil: the process environment).
	Environ func() []string
	// SessionGit is the identity of the generated session gitconfig and of
	// the commits foremand makes in session workspaces (D-082, session_git.*).
	// It is an owner key (D-074): Compose refuses an unset identity.
	SessionGit wsgit.Identity
	// SecretsDir is runtime.toml secrets_dir (D-026); Workers is
	// parallel.workers (CF-04). Both are owner keys.
	SecretsDir string
	// TmpRoot is runtime.toml tmp_root (D-499): where the per-Run temp dirs
	// live. Empty means /tmp.
	TmpRoot string
	// ProdSecretDirs are the directories sessions may neither read nor write
	// (D-335 PR-11): secrets_dir and the dsn_from.dir of every project.
	ProdSecretDirs []string
	// LoopbackAddrs are the addresses of live services no sandbox may reach (D-650).
	LoopbackAddrs []string
	Workers       int
	// ModelQuotaFloorPct and ModelQuotaWarnPct are runtime.toml
	// resources.model_quota_floor_percent / _warn_percent (RES-MODEL); 0 keeps
	// the registry default.
	ModelQuotaFloorPct, ModelQuotaWarnPct int
	// LiveNoDeploy is live.no_deploy_paths per project (D-331); a missing entry means the defaults.
	LiveNoDeploy map[string][]string
	// Notify is notify.toml (CF-08, D-098 ⑤): the owner's chat and the quiet
	// window. A zero ChatID switches notifications and intake off.
	Notify schema.Notify
	// TelegramURL overrides https://api.telegram.org (tests point it at a fake).
	TelegramURL string
	// TelegramMinInterval is the pause between two Telegram sends: zero is the
	// sender's default (1 s), negative none. Tests whose clock is fake and not
	// moved by the sender's waits switch it off.
	TelegramMinInterval time.Duration
	// MainWindow overrides how the answer to a decision note reaches a running
	// main window (D-528); nil uses the window package. Tests set it.
	MainWindow *MainWindow
	// Harness is "scripted" or "claude".
	Harness string
	// Models maps a role to its model name (skills.yaml in the daemon).
	Models map[string]string
	// Scripts maps a role to its script path (scripted harness).
	Scripts map[api.Role]string
	// ScriptFor, if set, picks the script of each Run at launch (scripted
	// harness) and takes precedence over Scripts; empty falls back to Scripts.
	ScriptFor func(role api.Role, stepID string) string
	// Path is the session PATH; it is passed explicitly, never inherited.
	Path string
	// Mise is the owner's mise data directory the sandbox reads so `mise exec`
	// finds the installed tools (D-381); zero when mise is not on foremand's PATH.
	Mise policy.MiseDirs
	// ToolReport holds, per project, the tools it runs that its mise.toml does
	// not declare (D-383); nil reports nothing.
	ToolReport *policy.ToolReport
	// L0, L0FullOn and PRBodyMustMatch are the project's l0, l0_full_on and
	// pr.body_must_match (D-100).
	L0              [][]string
	L0FullOn        []string
	PRBodyMustMatch []string
	// Profile: [profile.<lang>] with l0 as [profile.go] l0; Profiles: the
	// language profiles (D-135; nil only in unit tests, which keep l0 as given).
	Profile  map[string]model.ProfileOverride
	Profiles []model.Profile
	// PRBodyAppend is pr.body_append (D-101), PRBodyCheck pr.body_check (D-165).
	// PRLive, when set, gives the current pr table of a project and takes
	// precedence (D-161).
	PRBodyAppend string
	// CoderContextFiles is coder.context_files (D-224): repo-relative files put verbatim into the coder context.
	CoderContextFiles []string
	PRBodyCheck       []string
	PRLive            func(project string) schema.PR
	// CILive gives the project table in force, with its [[ci]] rows (D-192);
	// nil in unit tests, which then leave the CI kit off.
	CILive func(project string) schema.Project
	// NotifyLive gives the notify.toml in force (D-265: ask_remind_every is read
	// from it on every pump tick); nil in unit tests, which then use Notify.
	NotifyLive func() schema.Notify
	// LocalBind is access.local_bind (D-103): sessions and L0 may bind
	// loopback ports.
	LocalBind bool
	// SysvIPC is access.sysv_ipc (D-313): sessions and L0 may use System V
	// shared memory and semaphores.
	SysvIPC bool
	// R1Declared is access.r1_declared (D-365): external hosts allowed in the
	// network allowlist of sessions, L0 and the onboarding trial.
	R1Declared []string
	// RectifyUntil is admission.rectify_until (D-323), "" when unset.
	RectifyUntil string
	// L0MaxProcs is l0_budget.gomaxprocs (CF-12, D-049 ④): GOMAXPROCS for
	// every L0 command, which also caps the go command's parallel builds.
	L0MaxProcs int
	// L0Timeout is l0_budget.timeout (CF-12, D-195): the limit of one L0 command.
	L0Timeout time.Duration
	// More are the projects beyond the first, which the fields above and
	// Project, Remote, Repo, RepoPath and DefaultBranch describe (D-100: one
	// daemon serves every project of config/projects/).
	More []ProjectConfig
	// Tracked are the tracking-only projects (D-124 ②): foremand opens their
	// mirror to read the tracked branch and nothing else.
	Tracked      []TrackedConfig
	peers        []string // set by forProject: the other projects' names
	Constitution string
	// Guardrails is the first project's H6 path list (merge needs the owner when
	// the diff matches), built by the daemon from the embedded spec/guardrails.yaml
	// and the project's [guardrails] (D-311); More projects carry their own.
	// Forbidden is the globs L0 refuses.
	Guardrails []model.Guardrail
	Forbidden  []string

	// Ledger is the reservation book. It is required: Compose fails without it.
	Ledger *ledger.Ledger

	OnTransition func(stepID string, ev state.Event, out state.Outcome)
	// RequireTerms is require_terms of the project (D-692).
	RequireTerms    bool
	SecretScanWaive string // secret_scan_waive (D-704)
	// Leaks replaces the pinned gitleaks in tests; no configuration sets it.
	Leaks stagecheck.LeakScanner
	// Logf, if set, receives failures that do not stop a requirement.
	Logf func(format string, args ...any)
	// SpawnCheck, if set, starts the background L0 run (D-202) in place of a goroutine.
	// Scenario tests pass an inline one so a Tick that dispatches a check also ends it.
	SpawnCheck func(f func())
	Stale      func(name string) ([]procid.Stale, error) // the process-table scan of D-574; nil turns that notice off
	// Log, if set, is the structured logger (D-108): transitions, run start
	// and end, health results and issue-log entries are recorded on it with
	// project, req, step and run attributes. When set, the daemon's own
	// lines go to it instead of LoopOptions.Out.
	Log *slog.Logger
}

// App is the wired daemon core.
type App struct {
	Stores   *sqlite.Stores
	Sched    *sched.Scheduler
	Engine   *state.Engine
	Gate     *gate.Gate
	Meters   *meter.Store
	meterCfg meter.Config // the gate and watcher config, also the status pause line
	agyUsage *AgyUsage    // D-521; nil until the daemon wires it
	// History writes the hourly resource_usage rows and Watch raises the
	// resource alerts from them (D-120).
	History *history.History
	Watch   *history.Watcher
	Ops     *ops.Ops
	Git     *wsgit.Runner
	// Project is the first project; its Mirror, Integ, ProjectID and CacheDir
	// are promoted, so a single-project caller reads them off the App.
	*Project
	Projects []*Project
	// Tracked are the mirrors of the tracking-only projects.
	Tracked         []*Tracked
	lastTrackedSync time.Time
	mirrors         session.Refresher //the idle refresh of the project mirrors (D-190)
	// Digest is the daily digest (D-124 ③); nil when notification is off.
	Digest *digest.Digester
	// records writes the run record of finished requirements (D-194).
	records *runrecord.Recorder
	// bgWarm is the startup warm-up of WarmAsync (D-241).
	bgWarm bgWarm
	// toolRun is the tool version work (toolsdaemon.go, D-537); nil until UseTools.
	toolRun *toolwire.Runner
	// noterIn is the sandbox policy of the first project, used by the
	// run-note session (D-206).
	noterIn *policy.Inputs
	// volume watches for the OS denying foreman its volume (D-542).
	volume *volume.Monitor
	// Startup is the list of D-047 check lines (what `foreman status` prints).
	Startup []recover.Check

	log        *slog.Logger      // nil: lines go to LoopOptions.Out
	issues     *failure.IssueLog // the foreman issue log (D-105 1)
	backupNext time.Time         // after a failed backup, none is tried before this time (backup.go)
	cacheNext  atomic.Int64      // unix nanoseconds: no cache trim is started before this time (cachetrim.go, D-385)
	cacheBusy  atomic.Bool
	windows    shorttmp.WindowCaches // the hourly cap of the window Go caches (D-657)
	quota      *failure.Quota        // usage-limit pause (D-173); nil when there is no breaker
	breaker    *failure.Breaker      // the global circuit breaker (D-110 1); nil in tests that do not look at it
	healthBusy atomic.Bool
	// Onboard holds the results of the privacy onboarding checks (OB-4..OB-8);
	// a project is served only while none failed. obTargets are what it checks.
	Onboard    *onboard.Onboarding
	obTargets  map[string]onboard.ObTarget
	rehearseIn func(ctx context.Context, project string) (rehearse.Inputs, error) // D-425 inputs; set by wireOnboarding
	// CIKit is the CI coverage kit (D-192); ciSend and ciQuiet are its chat.
	CIKit       *cikit.Kit
	ciSend      func(ctx context.Context, text string) error
	ciQuiet     func() bool
	onboardBusy atomic.Bool
	healthWG    sync.WaitGroup
	Privacy     privreview.Daily
	jobs        jobs.Runner // D-693
	sandbox     failure.SandboxProbe
	// the periodic default branch look (D-371); basePolled is owned by the one running it.
	baseBusy   atomic.Bool
	ghBusy     atomic.Bool  // the GitHub mirror pass (D-494) is running
	ghForce    atomic.Bool  // the next mirror pass ignores its schedule (sync now, D-506)
	syncNowMu  sync.Mutex   // serialises the sync-now rate limit (D-506)
	sweepBusy  atomic.Bool  // the periodic worktree sweep (D-450) is running
	sweepNext  atomic.Int64 // UnixNano before which it does not start again
	basePolled map[string]time.Time
	// live is the merged-to-live tracking (D-331); nil in tests that do not look at it.
	live      *liveRun
	checkouts window.CheckoutPass // the project directory update (checkouts.go, D-565)
	// life is what /health and /lifecycle/* answer from (D-140).
	life  *server.Life
	drain drainTrack // D-255: when the drain in force began
}

// Close releases the stores and their directory lock.
func (a *App) Close() error {
	a.stopWarm()
	return a.Stores.Close()
}

// NewGate builds the Gate. gate.New falls back to a private in-memory ledger
// when none is given (so forge and harness tests need not import ledger,
// MD-6); production wiring must never get that silent fallback, because a
// ledger the daemon cannot see breaks RC-2 recovery and the merge-slot
// accounting.
func NewGate(o gate.Options) (*gate.Gate, error) {
	if o.Ledger == nil {
		return nil, errors.New("compose: gate needs the daemon's ledger (RC-2); refusing the in-memory fallback")
	}
	return gate.New(o), nil
}

// useTarget applies the project's target_branch (D-205) to the mirror and
// refuses one the remote does not have (after one fetch, for a mirror cloned
// before the branch existed).
func useTarget(ctx context.Context, m *session.Mirror, target string) error {
	m.UseTarget(target)
	if target == "" {
		return nil
	}
	if _, err := m.BranchSHA(ctx, target); err != nil {
		if uerr := m.Update(ctx); uerr != nil {
			return fmt.Errorf("compose: target_branch %q: %w", target, uerr)
		}
		if _, err := m.BranchSHA(ctx, target); err != nil {
			return fmt.Errorf("compose: target_branch %q: %w", target, err)
		}
	}
	return nil
}

// openMirror reuses the mirror of an earlier run after checking that it is a
// bare repository of the configured remote.
func openMirror(ctx context.Context, g *wsgit.Runner, dir, remote string) (*session.Mirror, error) {
	m := session.OpenMirror(g, dir)
	if _, err := m.DefaultBranch(ctx); err != nil {
		return nil, fmt.Errorf("compose: %s is not a usable mirror: %w", dir, err)
	}
	url, err := m.RemoteURL(ctx)
	if err != nil {
		return nil, fmt.Errorf("compose: mirror %s has no origin: %w", dir, err)
	}
	if url != remote {
		return nil, fmt.Errorf("compose: mirror %s tracks %q, config says %q", dir, url, remote)
	}
	return m, nil
}

// Compose opens the stores and builds the engine, gate, forge, harness,
// sandbox launcher, workspace and scheduler.
func Compose(ctx context.Context, cfg Config) (*App, error) {
	if cfg.Clock == nil {
		return nil, errors.New("compose: clock is required")
	}
	if err := launch.UseTmpRoot(cfg.TmpRoot); err != nil {
		return nil, fmt.Errorf("compose: %w", err)
	}
	if cfg.Ledger == nil {
		return nil, errors.New("compose: gate needs the daemon's ledger (RC-2); refusing the in-memory fallback")
	}
	if cfg.SessionGit.Name == "" || cfg.SessionGit.Email == "" {
		return nil, errors.New("compose: session_git.name and session_git.email are owner keys (D-074); no built-in identity")
	}
	names := cfg.ProjectNames()
	checks, err := recover.Preflight(cfg.Home, names...)
	if err != nil {
		return nil, err
	}
	stores, err := sqlite.OpenWait(ctx, filepath.Join(cfg.Home, "db"), cfg.Clock, sqlite.LockWait{Max: cfg.LockWait, Logf: cfg.Logf})
	if err != nil {
		return nil, err
	}
	if err := refuseLiveLegacy(ctx, stores.Work); err != nil {
		_ = stores.Close()
		return nil, err
	}
	app := &App{Stores: stores, Startup: checks, records: newRunRecorder(stores, cfg)}
	app.live = newLiveRun(cfg, stores)
	if err := app.wire(ctx, cfg); err != nil {
		_ = stores.Close()
		return nil, err
	}
	// Compose may run on a FOREMAN_HOME a previous daemon used: rebuild the
	// ledger from the Runs that hold reservations and hand the leases over.
	rep, err := recover.Startup(ctx, recover.Deps{Stores: stores, Gate: app.Gate, Ledger: cfg.Ledger, Project: names[0], Home: cfg.Home, TmpRoot: shortTmpRoot(), Clock: cfg.Clock, Procs: stages.LaunchProcs{}})
	app.Startup = append(app.Startup, rep.Checks...)
	if err != nil {
		_ = stores.Close()
		return nil, err
	}
	app.Startup = append(app.Startup, failure.GitVersions{Work: stores.Work, Clock: cfg.Clock, Logf: cfg.Logf}.Check(ctx, app.Git.Bin(), cfg.Path)...)
	app.Startup = append(app.Startup, failure.Gitleaks{Work: stores.Work, Clock: cfg.Clock, Logf: cfg.Logf}.Check(ctx))
	app.Sched.AdoptLeases(rep.Leases)
	// D-127: a project is served only after its privacy items passed; GitHub
	// being unreachable counts as failing (rechecked every few minutes). D-364:
	// the daemon sets OnboardAsync, binds /health first and lets the loop's
	// background pass check; until a project's check passes it is not served.
	if !cfg.OnboardAsync {
		app.CheckOnboarding(ctx)
	}
	// Warming the project cache is an optimisation: a failure is reported in
	// the startup checks, never a reason to refuse the start (runs then use
	// empty caches).
	app.ownWarms()
	if cfg.WarmAsync {
		// D-241: the daemon listens first; keeper's health check must not wait for a warm-up.
		app.startWarm(ctx, cfg)
		return app, nil
	}
	app.Startup = append(app.Startup, app.WarmCache(ctx, cfg))
	return app, nil
}

// shortTmpRoot is where the per-Run TMPDIRs live (D-102); empty when /tmp
// cannot be resolved, which leaves them alone.
func shortTmpRoot() string {
	root, err := launch.ShortTmpRoot()
	if err != nil {
		return ""
	}
	return root
}

// OwnSecrets are the secret values foreman holds in memory: the privacy
// gates and owner-text checks match them exactly and refuse or mask them
// whatever their shape (D-287). Empty values are left out; nothing prints them.
func (c Config) OwnSecrets() []string {
	return slices.DeleteFunc([]string{c.GitHubToken, c.ModelToken}, func(v string) bool { return v == "" })
}

// advisoryLogf is the Warn of a privacy gate: advisory findings go to the log
// only (D-287).
func advisoryLogf(cfg Config) func(string) {
	return func(text string) {
		if cfg.Logf != nil {
			cfg.Logf("%s", text)
		}
	}
}
