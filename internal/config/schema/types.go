// Package schema loads and validates the owner's configuration files under
// FOREMAN_HOME/config (config.yaml CF-01..CF-12). Defaults live here, in code
// (CD-05); a config file lists only overrides. Unknown keys and bad values
// are rejected with errors that name the file and key.
//
// Files: runtime.toml (CF-04, CF-05, CF-09, CF-11, secrets_dir), roles.toml
// (CF-02), notify.toml (CF-08) and projects/<name>.toml (CF-01, CF-06, CF-07, CF-12). Secrets are
// never configuration: only the secrets_dir path appears here (D-026).
package schema

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// Duration is a TOML string such as "120s" or "45m".
type Duration time.Duration

// UnmarshalText parses a Go duration string.
func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return fmt.Errorf("invalid duration %q (want e.g. \"120s\")", string(b))
	}
	*d = Duration(v)
	return nil
}

// MarshalText renders the duration as a Go duration string.
func (d Duration) MarshalText() ([]byte, error) { return []byte(time.Duration(d).String()), nil }

// D converts to time.Duration.
func (d Duration) D() time.Duration { return time.Duration(d) }

// Effective is the validated configuration with defaults applied.
type Effective struct {
	Runtime  Runtime
	Roles    map[string]Role
	Notify   Notify
	Projects map[string]Project

	ignored []string // legacy keys skipped while loading (D-262)
}

// Models returns role -> model name, the shape internal/app Config.Models uses.
func (e *Effective) Models() map[string]string {
	m := make(map[string]string, len(e.Roles))
	for name, r := range e.Roles {
		m[name] = r.Model
	}
	return m
}

// CoderRetryUpgrade is the model the coder's last retries run on, or "" for no
// upgrade: the default "none" (and an empty value) mean none (D-220).
func (e *Effective) CoderRetryUpgrade() string {
	if m := e.Roles["coder"].RetryUpgradeModel; m != "none" {
		return m
	}
	return ""
}

// Efforts returns role -> effort for the roles that set one (D-162).
func (e *Effective) Efforts() map[string]string {
	m := map[string]string{}
	for name, r := range e.Roles {
		if r.Effort != "" {
			m[name] = r.Effort
		}
	}
	return m
}

// CacheTTLs returns role -> cache_ttl for the roles that set one (D-162).
func (e *Effective) CacheTTLs() map[string]string {
	m := map[string]string{}
	for name, r := range e.Roles {
		if r.CacheTTL != "" {
			m[name] = r.CacheTTL
		}
	}
	return m
}

// Runtime is runtime.toml.
type Runtime struct {
	// SecretsDir is the directory holding foreman.<name> secret files
	// (D-026). Empty means not configured; readers then refuse.
	SecretsDir string `toml:"secrets_dir"`
	// TmpRoot is the directory the per-Run temp dirs and the ship gate's
	// scratch dirs live in (D-499). Empty means the system temp dirs.
	TmpRoot    string        `toml:"tmp_root"`
	Parallel   Parallel      `toml:"parallel"`       // CF-04
	Limits     Limits        `toml:"limits"`         // CF-05
	Improve    Improve       `toml:"improve"`        // CF-09
	Resources  ResourceCfg   `toml:"resources"`      // CF-11
	Sandbox    Sandbox       `toml:"sandbox"`        // D-080, D-081
	SessionGit SessionGit    `toml:"session_git"`    // D-082
	API        API           `toml:"api"`            // D-140
	Web        Web           `toml:"web"`            // D-490
	Run        Run           `toml:"run"`            // D-141
	Deadlines  Deadlines     `toml:"deadlines"`      // D-153
	Pipeline   Pipeline      `toml:"pipeline"`       // D-232
	Window     RuntimeWindow `toml:"window"`         // D-426
	Ship       Ship          `toml:"ship"`           // D-267
	Sweep      WorktreeSweep `toml:"worktree_sweep"` // D-450
	Tools      Tools         `toml:"tools"`          // D-536
	Models     ModelMap      `toml:"models"`         // D-582
	Docker     DockerPrune   `toml:"docker_prune"`   // D-602
}

// DockerPrune is the keeper's weekly cleanup of unused docker images (D-602).
// Apply false is the dry run: it only reports what it would delete.
type DockerPrune struct {
	Apply    bool     `toml:"apply"`
	Interval Duration `toml:"interval"`
}

// ModelMap is [models] (D-582): the full model id each claude alias resolves
// to for every claude foreman starts. An empty key leaves the alias to the CLI.
type ModelMap struct {
	Opus   string `toml:"opus"`
	Sonnet string `toml:"sonnet"`
	Haiku  string `toml:"haiku"`
}

// Env returns the environment variables Claude Code reads the alias mapping
// from, only for the keys that are set.
func (m ModelMap) Env() map[string]string {
	env := map[string]string{}
	for name, id := range map[string]string{
		"ANTHROPIC_DEFAULT_OPUS_MODEL": m.Opus, "ANTHROPIC_DEFAULT_SONNET_MODEL": m.Sonnet, "ANTHROPIC_DEFAULT_HAIKU_MODEL": m.Haiku} {
		if id != "" {
			env[name] = id
		}
	}
	return env
}

// Tools is the machine-specific side of the tool release watch (D-536).
type Tools struct {
	// PostInstall is the argv of the hook run after a new tool version is
	// installed, as <argv...> <tool> <version> <install dir>, without a shell.
	// Empty means no hook.
	PostInstall []string `toml:"post_install"`
}

// WorktreeSweep is the periodic stale-worktree sweep of foremand (D-450).
type WorktreeSweep struct {
	Repos    []string `toml:"repos"` // empty: off
	Interval Duration `toml:"interval"`
	Idle     Duration `toml:"idle"`
}

// Ship configures "foreman ship" (D-267): the branches it merges into and
// pushes, the CI workflow it waits for, and its time limits.
type Ship struct {
	Remote         string   `toml:"remote"`
	DevBranch      string   `toml:"dev_branch"`
	CIBranch       string   `toml:"ci_branch"`
	Workflow       string   `toml:"workflow"`
	CIPoll         Duration `toml:"ci_poll"`
	CITimeout      Duration `toml:"ci_timeout"` // whole CI wait, including the one rerun
	VerifyTimeout  Duration `toml:"verify_timeout"`
	AdvisorModel   string   `toml:"advisor_model"`
	AdvisorTimeout Duration `toml:"advisor_timeout"`
	GithubAPI      string   `toml:"github_api"` // API base URL; empty = forge default; tests use a local server
	// CleanupCommand is a command line (split on spaces) run in the repository
	// after a successful deploy to sweep stale worktrees; empty = off (D-330).
	CleanupCommand string `toml:"cleanup_command"`
}

// Pipeline selects the state machine of new requirements and whether the
// blueprint flow resumes its coder sessions (D-232).
type Pipeline struct {
	DefaultFlow   string `toml:"default_flow"`
	SessionResume bool   `toml:"session_resume"`
	// The GitHub polling of a step waiting for CI or a merge (D-119, D-362).
	PollInterval     Duration `toml:"poll_interval"`
	PollSlowInterval Duration `toml:"poll_slow_interval"`
	PollSlowAfter    Duration `toml:"poll_slow_after"`
	// How often the daemon reads the CI of each project's default branch (D-371).
	BasePollInterval Duration `toml:"base_poll_interval"`
}

// BasePoll is the default branch poll interval; a nil or unset Pipeline is 5m.
func (p *Pipeline) BasePoll() time.Duration {
	if p == nil || p.BasePollInterval <= 0 {
		return 5 * time.Minute
	}
	return p.BasePollInterval.D()
}

// Flow is the configured default flow; a nil Pipeline (not configured, only
// test harnesses) leaves it empty and the engine falls back (D-260).
func (p *Pipeline) Flow() string {
	if p == nil {
		return ""
	}
	return p.DefaultFlow
}

// Resume reports whether coder sessions are resumed; a nil Pipeline is yes.
func (p *Pipeline) Resume() bool { return p == nil || p.SessionResume }

// Polls returns the poll intervals (interval, slow interval, slow-after);
// nil receiver gives zeros, which the scheduler treats as its defaults (D-362).
func (p *Pipeline) Polls() (interval, slow, slowAfter time.Duration) {
	if p == nil {
		return 0, 0, 0
	}
	return p.PollInterval.D(), p.PollSlowInterval.D(), p.PollSlowAfter.D()
}

// Deadlines are the waiting periods of D-153. InfraBackoff is a comma
// separated list of durations (the generated defaults carry strings only).
type Deadlines struct {
	QueuedAlert    Duration `toml:"queued_alert"`
	AskReminder    Duration `toml:"ask_reminder"`
	ParkedReminder Duration `toml:"parked_reminder"`
	InfraBackoff   string   `toml:"infra_backoff"`
}

// InfraLadder parses InfraBackoff.
func (d Deadlines) InfraLadder() ([]time.Duration, error) {
	var out []time.Duration
	for _, p := range strings.Split(d.InfraBackoff, ",") {
		v, err := time.ParseDuration(strings.TrimSpace(p))
		if err != nil || v <= 0 {
			return nil, fmt.Errorf("bad duration %q", p)
		}
		out = append(out, v)
	}
	return out, nil
}

// Run holds the Run lifecycle thresholds of D-141: how long a session may be
// silent, and how many streams of Runs that ended well are kept.
type Run struct {
	SilentAfter     Duration `toml:"silent_after"`      // 0 switches silence detection off
	SilentBashGrace Duration `toml:"silent_bash_grace"` // added to a pending Bash timeout
	KeepOKStreams   int      `toml:"keep_ok_streams"`   // 0 keeps none
	QuotaFallback   Duration `toml:"quota_fallback"`    // pause when a usage-limit message names no reset time (D-173)
	QuotaScarceFor  Duration `toml:"quota_scarce_for"`  // after a pause only P0/P1 dispatch for this long; 0 is off (D-210)
}

// API is the loopback HTTP of foremand that keeper talks to (D-140): /health
// and /lifecycle/* only. Listen is host:port on a loopback address.
type API struct {
	Listen string `toml:"listen"`
}

// Web is foreman web (D-490): Listen is a loopback host:port that tailnet
// forwarding (done outside foreman) points at. It is the only web key.
type Web struct {
	Listen string `toml:"listen"`
}

// Sandbox holds the owner-supplied paths of the read allowlist (D-080, D-081).
// Nothing here is inferred by the program.
type Sandbox struct {
	SrtPath string `toml:"srt_path"` // srt executable
	// SrtSysvPath is an srt build whose profile also allows System V IPC,
	// used for projects with access.sysv_ipc (D-313); unset when none is.
	SrtSysvPath string `toml:"srt_sysv_path"`
	// HeadlessShell is the chrome-headless-shell executable sessions render
	// pages with (D-524); unset turns rendering off.
	HeadlessShell string   `toml:"headless_shell"`
	NodeDir       string   `toml:"node_dir"`   // real node directory, not a mise shim
	ReadPaths     []string `toml:"read_paths"` // extra readable paths (toolchains)
	DenyRoots     []string `toml:"deny_roots"` // owner home, data volume roots
	// DenyLoopbackPorts are live loopback ports keeper does not run (D-652).
	DenyLoopbackPorts []int `toml:"deny_loopback_ports" json:",omitempty"`
	// Resource limits of a session tree (D-443). SessionNice is the priority
	// penalty (0 = off); a descendant that is not an agent CLI or a build/test
	// runner and stays at CPUWatchPercent or more for longer than CPUWatchAfter
	// is killed (percent 0 or after 0 = off).
	SessionNice     int      `toml:"session_nice"`
	CPUWatchPercent int      `toml:"cpu_watch_percent"`
	CPUWatchAfter   Duration `toml:"cpu_watch_after"`
}

// SessionGit is the identity of the generated session .gitconfig (D-082).
type SessionGit struct {
	Name  string `toml:"name"`
	Email string `toml:"email"` // a noreply address (privguard P4)
}

// Parallel is CF-04.
type Parallel struct {
	Workers             int `toml:"workers"`               // global session workers
	StepsPerRequirement int `toml:"steps_per_requirement"` // parallel steps per requirement
}

// Limits is CF-05: retry caps (D-053 ladder), review rounds, PR split, H4.
type Limits struct {
	CheckFail      int     `toml:"check_fail"`
	ReviewRounds   int     `toml:"review_rounds"`
	MergeConflict  int     `toml:"merge_conflict"`
	BadResult      int     `toml:"bad_result"`
	Infra          int     `toml:"infra"`
	Replans        int     `toml:"replans"`
	FixSteps       int     `toml:"fix_steps"`
	PRSplitLines   int     `toml:"pr_split_lines"`
	H4BudgetFactor float64 `toml:"h4_budget_multiplier"`
}

// Improve is CF-09 (the improve stage is phase v2).
type Improve struct {
	MinIntervalHours int `toml:"min_interval_hours"`
	WeeklyCap        int `toml:"weekly_cap"`
}

// ResourceCfg is CF-11 (design/resources.yaml numbers).
type ResourceCfg struct {
	GitHubRestPerHour    int `toml:"github_rest_per_hour"`
	GitHubGraphQLPerHour int `toml:"github_graphql_points_per_hour"`
	GitHubWritePerMinute int `toml:"github_write_per_minute"`
	GitHubWritePerHour   int `toml:"github_write_per_hour"`
	GitHubMergeReserve   int `toml:"github_merge_push_pr_reserve"`
	L0Slots              int `toml:"l0_slots"`
	DiskFloorGiB         int `toml:"disk_floor_gib"`
	CacheMaxGiB          int `toml:"cache_max_gib"` // D-385
	QuotaFloorPercent    int `toml:"model_quota_floor_percent"`
	QuotaWarnPercent     int `toml:"model_quota_warn_percent"`
}

// Notify is notify.toml (CF-08, D-098 ⑤). The bot token is a secret, not a
// key (D-026).
type Notify struct {
	// ChatID is the owner's chat; 0 switches notifications and intake off.
	ChatID     int64  `toml:"chat_id"`
	QuietStart string `toml:"quiet_start"` // "HH:MM"; with quiet_end, the window without messages
	QuietEnd   string `toml:"quiet_end"`
	Timezone   string `toml:"timezone"` // IANA name for the window; empty: UTC
	// AskRemindEvery is how often an unanswered hand-off ask is sent again; 0 = never (D-265).
	AskRemindEvery Duration `toml:"ask_remind_every"`
	// LiveAlarmAfter: a merged requirement not live after this long is alarmed once; 0 = off (D-331).
	LiveAlarmAfter Duration `toml:"live_alarm_after"`
	// StuckAfter: a stuck or handed-back requirement goes to Telegram after this long unhandled; 0 = off (D-331).
	StuckAfter Duration `toml:"stuck_after"`
	// IdleAfter: a requirement in reviewing, ci_wait or merging with no push, check or state change this long is reported once; 0 = off (D-362).
	IdleAfter Duration `toml:"idle_after"`
	// StallAfter: a stall (an open ask, a merged requirement not live, a failed self-check) is routed to the window that must act after this long; 0 = off (D-427).
	StallAfter Duration `toml:"stall_after"`
	// StallRemindAfter: a stall still open this long after it was told is told once more; 0 = no reminder (D-427).
	StallRemindAfter Duration `toml:"stall_remind_after"`
	// HandoffEscalateAfter: a hand-off a window was asked to settle and nobody did in this long goes to the owner; 0 = never (D-454).
	HandoffEscalateAfter Duration `toml:"handoff_escalate_after"`
	// StallAutoRetry: a CI failure unrelated to the diff is retried once by the program (D-427).
	StallAutoRetry bool `toml:"stall_auto_retry"`
}

// Role is one entry of roles.toml (CF-02).
type Role struct {
	Model     string   `toml:"model"`
	Effort    string   `toml:"effort"`     // "", low, medium, high, xhigh, max
	MaxTokens int      `toml:"max_tokens"` // 0 = bounded by max_turns and timeout only (PP-5)
	MaxTurns  int      `toml:"max_turns"`  // 0 = the harness default (D-155)
	Timeout   Duration `toml:"timeout"`
	// Advisor: whether a session may consult the advisor model (D-044 ②).
	Advisor      bool   `toml:"advisor"`
	AdvisorModel string `toml:"advisor_model"`
	// RetryUpgradeModel is the model of the Run after the retry cap − 1
	// (D-044 ①); only meaningful for coder. "none" = no upgrade (D-220).
	RetryUpgradeModel string `toml:"retry_upgrade_model"`
	// CacheTTL is the prompt-cache lifetime of the role's sessions (D-162):
	// "5m" or "1h"; empty leaves the claude default.
	CacheTTL string `toml:"cache_ttl"`
}

// Project is projects/<name>.toml. Name comes from the file name.
type Project struct {
	Name          string     `toml:"-"`
	RepoPath      string     `toml:"repo_path"`   // CF-01
	GitHubRepo    string     `toml:"github_repo"` // owner/name
	DefaultBranch string     `toml:"default_branch"`
	TargetBranch  string     `toml:"target_branch"` // D-205
	Share         int        `toml:"share"`         // D-211: weight 1..100 of the project's share of dispatch
	Services      []Service  `toml:"service"`
	Databases     []Database `toml:"database"`
	PIIMask       []string   `toml:"pii_mask"` // regular expressions
	L0            [][]string `toml:"l0"`       // argv lists
	// D-636: omitempty keeps the recorded config hash of a project without one.
	ApprovedImages []ApprovedImage `toml:"approved_image" json:",omitempty"`
	L0FullOn       []string        `toml:"l0_full_on"` // D-100: globs that turn {affected_go_packages} into ./...
	// Profile is [profile.<lang>] (D-135): per-language command overrides.
	Profile map[string]ProfileTable `toml:"profile"`
	// CI lists the checks the project's CI runs on a pull request (D-167).
	CI        []CICheck    `toml:"ci"`
	PR        PR           `toml:"pr"`        // D-100 ③
	Coder     ProjectCoder `toml:"coder"`     // D-224
	L0Budget  L0Budget     `toml:"l0_budget"` // CF-12
	Access    Access       `toml:"access"`    // CF-06
	Admission Admission    `toml:"admission"` // D-323
	Prod      Prod         `toml:"prod"`      // CF-07
	// TrackingOnly marks a project foremand only tracks (D-124 ②): no
	// sessions, no dispatch, no merge. TrackedBranch is the branch whose git
	// history carries the Req trailers; it is required with TrackingOnly.
	TrackingOnly  bool   `toml:"tracking_only"`
	TrackedBranch string `toml:"tracked_branch"`
	// Draft is [draft] (D-305): what `foreman draft check` knows about the
	// project's module layout.
	Draft ProjectDraft `toml:"draft"`
	// Guardrails is [guardrails] (D-311): the project's additions to the H6 list.
	Guardrails Guardrails `toml:"guardrails"`
	// Live is [live] (D-331).
	Live ProjectLive `toml:"live"`
	// Window is [window] (D-426).
	Window ProjectWindow `toml:"window"`
}

// ProjectLive is [live] of a project (D-331).
type ProjectLive struct {
	// NoDeployPaths replaces the default paths whose change alone is complete at merge.
	NoDeployPaths []string `toml:"no_deploy_paths"`
}

// Guardrails is [guardrails] of a project (D-311). Extra globs are appended to
// the base list of spec/guardrails.yaml and never replace it; ForemanRepo marks
// foreman's own repository, which also gets the entries with scope: foreman.
type Guardrails struct {
	Extra       []string `toml:"extra"`
	ForemanRepo bool     `toml:"foreman_repo"`
}

// ProjectDraft is [draft] of a project (D-305). Both lists empty: the wiring
// warning of draft check is off.
type ProjectDraft struct {
	// WiringModules are module path prefixes of the production wiring (the
	// main package that builds the pages and compute from config).
	WiringModules []string `toml:"wiring_modules"`
	// InputModules are module path prefixes of packages that take new inputs
	// (page and compute packages) and only matter once wired.
	InputModules []string `toml:"input_modules"`
}

// ProjectCoder is [coder] of a project (D-224).
type ProjectCoder struct {
	// ContextFiles are repo-relative files whose text goes verbatim into the
	// coder's context.md (project rules the coder cannot learn from a failure).
	ContextFiles []string `toml:"context_files"`
}

// CICheck is one [[ci]] entry (D-167): a check CI runs on a pull request and
// how L0 covers it. At most one of L0, SameAs and Waive is set; none means
// the check is declared but not covered, which status reports.
type CICheck struct {
	Name string `toml:"name"`
	// L0 is a command foreman runs in every L0, in the checkout root, after the
	// language commands. {base_sha} is the default-branch commit the step is
	// compared with (the pull request base of CI).
	L0 []string `toml:"l0"`
	// SameAs is a command the project's language L0 already runs (an element
	// of l0, [profile.<lang>] l0/full, or of the language profile).
	SameAs []string `toml:"same_as"`
	// Waive is why L0 does not run the check (needs docker, network, a browser).
	Waive string `toml:"waive"`
	// WaiveUntil is the optional last day (YYYY-MM-DD) the waive holds (D-192);
	// a waive without it holds until the owner removes it.
	WaiveUntil string `toml:"waive_until"`
	// Workflow, Job and Step key the row to the project's CI workflows (D-192):
	// the file under .github/workflows, a job id in it, and optionally one of
	// its steps (name, id or "#N", N from 1). A row naming only the job covers
	// the whole job. A row with only Name resolves by the job or step name.
	Workflow string `toml:"workflow"`
	Job      string `toml:"job"`
	Step     string `toml:"step"`
}

// ProfileTable is one [profile.<lang>] table (D-135): l0 and full replace the
// language profile's commands; an empty list switches that set off, an absent
// key keeps the profile's.
type ProfileTable struct {
	L0   *[][]string `toml:"l0"`
	Full *[][]string `toml:"full"`
	// Roots limits the language to these root directories and ExcludeRoots
	// removes roots (repository-relative, D-201); the L0 and the base run skip the rest.
	Roots        []string `toml:"roots"`
	ExcludeRoots []string `toml:"exclude_roots"`
}

// TermsFile is the global sensitive-terms list inside Dir (CF-13).
const TermsFile = "sensitive-terms.txt"

// ProjectTermsSuffix ends the name of a project's own terms list,
// config/projects/<project>.terms.txt (D-127 2). It is not a config file, so
// Load skips it.
const ProjectTermsSuffix = ".terms.txt"

// TermsPaths are the sensitive-terms lists that apply to project under home:
// the global one and, with a project, its own.
func TermsPaths(home, project string) []string {
	paths := []string{filepath.Join(home, Dir, TermsFile)}
	if project != "" {
		paths = append(paths, filepath.Join(home, Dir, ProjectsDir, project+ProjectTermsSuffix))
	}
	return paths
}

// Service declares a service of the project and where its logs are.
type Service struct {
	Name    string `toml:"name"`
	LogPath string `toml:"log_path"` // file log; at most one of log_path, container
	// Container is the docker container whose logs foreman prod reads with
	// docker logs (way = docker services have no host log file, D-432).
	Container string `toml:"container"`
}

// Database declares a database of the project for foreman prod (D-335).
type Database struct {
	Name    string   `toml:"name"`
	Kind    string   `toml:"kind"`     // sqlite, postgres, mysql
	Path    string   `toml:"path"`     // file path or DSN-free locator; no credentials
	Access  string   `toml:"access"`   // ro or rw; rw only for owner windows (PR-8)
	DSNFrom *DSNFrom `toml:"dsn_from"` // postgres: where the DSN lives (PR-10)
}

// DSNFrom names a key of a service's secrets env file; the value is never
// copied into the configuration.
type DSNFrom struct {
	Dir  string `toml:"dir"`  // absolute service secrets directory
	File string `toml:"file"` // env file inside Dir, e.g. <service>.env
	Key  string `toml:"key"`
}

// PR holds the project's pull request rules (D-100 ③).
type PR struct {
	BodyAppend    string   `toml:"body_append"`     // plain text appended to every PR body (D-101)
	BodyMustMatch []string `toml:"body_must_match"` // regular expressions, each must match the body
	BodyCheck     []string `toml:"body_check"`      // argv run on the generated body before the PR is sent (D-165)
	// BodyDerive is an argv whose stdout lines (derived from the diff) replace the coder's
	// PR-Body lines of the same prefix (D-258). Unset: the coder's lines are trusted.
	BodyDerive []string `toml:"body_derive"`
	// MigrationDirs are the repo-relative directories of numbered migration files (D-235); after
	// the default branch is merged into a requirement branch, a new file there whose number is
	// already taken goes back to the coder. Unset: not checked.
	MigrationDirs []string `toml:"migration_dirs"`
}

// L0Budget is CF-12 (default 120s / 2, D-195): the limit of one L0 command and
// GOMAXPROCS. The memory limit of D-049 was removed by D-195.
type L0Budget struct {
	Timeout    Duration `toml:"timeout"`
	GoMaxProcs int      `toml:"gomaxprocs"`
}

// Admission is D-323: the project admission standard's rectification deadline.
type Admission struct {
	// RectifyUntil is YYYY-MM-DD; empty means first-check date + 30 days.
	RectifyUntil string `toml:"rectify_until"`
}

// Access is CF-06: resource grants. Tier definitions are code (access.yaml).
type Access struct {
	R1Declared []string `toml:"r1_declared"`
	R2Approved []string `toml:"r2_approved"`
	// LocalBind lets the project's sessions and L0 bind loopback ports (D-103).
	LocalBind bool `toml:"local_bind"`
	// SysvIPC lets the project's sessions and L0 use System V shared memory
	// and semaphores, for an embedded Postgres (D-313).
	SysvIPC bool `toml:"sysv_ipc"`
}

// Prod is CF-07: the production read/write broker's limits (D-335).
type Prod struct {
	LinesMax   int         `toml:"lines_max"`
	SQLTimeout Duration    `toml:"sql_timeout"`
	HTTPAllow  []HTTPAllow `toml:"http_allow"`
}

// HTTPAllow is one extra loopback URL foreman prod http may GET.
type HTTPAllow struct {
	Name string `toml:"name"`
	URL  string `toml:"url"`
}

// ProjectWindow is [window] of a project (D-426): what its requirement windows
// may ask the daemon to do outside their sandbox. Agy is off unless enabled.
type ProjectWindow struct {
	AgyEnabled        bool     `toml:"agy_enabled"`
	AgyMaxPromptBytes int      `toml:"agy_max_prompt_bytes"`
	AgyTimeout        Duration `toml:"agy_timeout"`
	AgyPerHour        int      `toml:"agy_per_hour"`
}

// RuntimeWindow holds daemon-wide settings for requirement windows (D-426).
type RuntimeWindow struct {
	// AgyCommand is the agy executable foremand runs for windows; foremand
	// has no mise-activated PATH, so the owner may set an absolute path.
	AgyCommand string `toml:"agy_command"`
	// AgyHome is the HOME of that process, where the owner's dedicated agy
	// login lives. Empty keeps foremand's own HOME.
	AgyHome string `toml:"agy_home"`
}
