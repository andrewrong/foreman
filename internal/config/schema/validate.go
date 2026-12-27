package schema

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
)

var (
	projectNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	repoRE        = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	branchRE      = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
	modelRE       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:\-\[\]]*$`)
	itemRE        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*$`)
	// hostRE is an r1_declared entry (D-365): dot-separated labels, optionally
	// led by "*." over at least two labels (never a bare "*" or "*.com").
	hostRE = regexp.MustCompile(`^(\*\.(?:[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?\.)+)?(?:[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?)(?:\.[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?)*$`)
)

func dbKinds() map[string]bool {
	return map[string]bool{"sqlite": true, "postgres": true, "mysql": true}
}

func efforts() map[string]bool {
	return map[string]bool{"": true, "low": true, "medium": true, "high": true, "xhigh": true, "max": true}
}

func validProjectName(n string) bool { return projectNameRE.MatchString(n) }

// checker accumulates errors for one file.
type checker struct {
	file string
	errs []error
}

func (c *checker) bad(key, format string, a ...any) {
	c.errs = append(c.errs, fmt.Errorf("%s: %s: %s", c.file, key, fmt.Sprintf(format, a...)))
}

func (c *checker) rangeInt(key string, v, lo, hi int) {
	if v < lo || v > hi {
		c.bad(key, "%d out of range [%d, %d]", v, lo, hi)
	}
}

func (c *checker) absPath(key, v string, required bool) {
	switch {
	case v == "" && required:
		c.bad(key, "required")
	case v != "" && !filepath.IsAbs(v):
		c.bad(key, "must be an absolute path")
	case strings.ContainsRune(v, 0):
		c.bad(key, "contains NUL")
	}
}

// validateNotify checks the quiet window: both ends or neither, as HH:MM, and
// a time zone Go knows.
func validateNotify(file string, n *Notify) []error {
	c := &checker{file: file}
	if (n.QuietStart == "") != (n.QuietEnd == "") {
		c.bad("quiet_start", "quiet_start and quiet_end are set together")
	}
	for key, v := range map[string]string{"quiet_start": n.QuietStart, "quiet_end": n.QuietEnd} {
		if _, err := time.Parse("15:04", v); v != "" && err != nil {
			c.bad(key, "%q is not HH:MM", v)
		}
	}
	if _, err := time.LoadLocation(n.Timezone); err != nil {
		c.bad("timezone", "%q is not a time zone name", n.Timezone)
	}
	if n.AskRemindEvery.D() < 0 {
		c.bad("ask_remind_every", "must not be negative (0 switches the reminders off)")
	}
	if n.LiveAlarmAfter.D() < 0 {
		c.bad("live_alarm_after", "must not be negative (0 switches the alarm off)")
	}
	if n.StuckAfter.D() < 0 {
		c.bad("stuck_after", "must not be negative (0 switches the escalation off)")
	}
	if n.IdleAfter.D() < 0 {
		c.bad("idle_after", "must not be negative (0 switches the idle notice off)")
	}
	if n.StallAfter.D() < 0 {
		c.bad("stall_after", "must not be negative (0 switches the stall routing off)")
	}
	if n.HandoffEscalateAfter.D() < 0 {
		c.bad("handoff_escalate_after", "must not be negative (0 switches the escalation off)")
	}
	if n.StallRemindAfter.D() < 0 {
		c.bad("stall_remind_after", "must not be negative (0 switches the reminder off)")
	}
	return c.errs
}

func validateRuntime(file string, r *Runtime) []error {
	c := &checker{file: file}
	c.absPath("secrets_dir", r.SecretsDir, false)
	c.absPath("tmp_root", r.TmpRoot, false)
	c.tmpRootLen(r.TmpRoot)
	c.sandbox(r.Sandbox)
	c.sessionGit(r.SessionGit)
	c.api(r.API)
	c.web(r.Web)
	c.run(r.Run)
	c.deadlines(r.Deadlines)
	c.ship(r.Ship)
	switch f := r.Pipeline.DefaultFlow; f {
	case "blueprint":
	case "legacy":
		c.bad("pipeline.default_flow", "%q: the legacy flow was removed; set \"blueprint\" or drop the key (D-260)", f)
	default:
		c.bad("pipeline.default_flow", "%q is not blueprint", f)
	}
	c.polls(r.Pipeline)
	c.sweep(r.Sweep)
	c.tools(r.Tools)
	c.dockerPrune(r.Docker)
	c.models(r.Models)
	// Owner-required keys at zero are reported by missingOwnerKeys, not here.
	if r.Parallel.Workers != 0 {
		c.rangeInt("parallel.workers", r.Parallel.Workers, 1, 64)
	}
	c.rangeInt("parallel.steps_per_requirement", r.Parallel.StepsPerRequirement, 1, 64)
	l := r.Limits
	for _, f := range []struct {
		k string
		v int
	}{
		{"limits.check_fail", l.CheckFail}, {"limits.review_rounds", l.ReviewRounds},
		{"limits.merge_conflict", l.MergeConflict}, {"limits.bad_result", l.BadResult},
		{"limits.infra", l.Infra}, {"limits.replans", l.Replans},
		{"limits.fix_steps", l.FixSteps},
	} {
		c.rangeInt(f.k, f.v, 1, 100)
	}
	c.rangeInt("limits.pr_split_lines", l.PRSplitLines, 50, 100000)
	if l.H4BudgetFactor < 1 || l.H4BudgetFactor > 20 {
		c.bad("limits.h4_budget_multiplier", "%v out of range [1, 20]", l.H4BudgetFactor)
	}
	if r.Improve.MinIntervalHours != 0 {
		c.rangeInt("improve.min_interval_hours", r.Improve.MinIntervalHours, 1, 24*365)
	}
	c.rangeInt("improve.weekly_cap", r.Improve.WeeklyCap, 0, 100)
	x := r.Resources
	c.rangeInt("resources.github_rest_per_hour", x.GitHubRestPerHour, 1, 1_000_000)
	c.rangeInt("resources.github_graphql_points_per_hour", x.GitHubGraphQLPerHour, 1, 1_000_000)
	c.rangeInt("resources.github_write_per_minute", x.GitHubWritePerMinute, 1, 10_000)
	c.rangeInt("resources.github_write_per_hour", x.GitHubWritePerHour, 1, 100_000)
	c.rangeInt("resources.github_merge_push_pr_reserve", x.GitHubMergeReserve, 0, 1_000_000)
	c.rangeInt("resources.l0_slots", x.L0Slots, 1, 64)
	c.rangeInt("resources.disk_floor_gib", x.DiskFloorGiB, 0, 1_000_000)
	c.rangeInt("resources.cache_max_gib", x.CacheMaxGiB, 0, 1_000_000) // 0 means the default
	c.rangeInt("resources.model_quota_floor_percent", x.QuotaFloorPercent, 0, 100)
	c.rangeInt("resources.model_quota_warn_percent", x.QuotaWarnPercent, 0, 100)
	if x.QuotaWarnPercent < x.QuotaFloorPercent {
		c.bad("resources.model_quota_warn_percent", "must not be below model_quota_floor_percent")
	}
	if x.GitHubWritePerMinute > x.GitHubWritePerHour {
		c.bad("resources.github_write_per_minute", "must not exceed github_write_per_hour")
	}
	return c.errs
}

func validateRoles(file string, roles map[string]Role) []error {
	c := &checker{file: file}
	for _, n := range RoleNames() {
		r := roles[n]
		k := "role." + n + "."
		if !modelRE.MatchString(r.Model) {
			c.bad(k+"model", "invalid model name %q", r.Model)
		}
		if !efforts()[r.Effort] {
			c.bad(k+"effort", "invalid effort %q (low, medium, high, xhigh, max or empty)", r.Effort)
		}
		if r.CacheTTL != "" && r.CacheTTL != "5m" && r.CacheTTL != "1h" {
			c.bad(k+"cache_ttl", "invalid cache_ttl %q (5m, 1h or empty)", r.CacheTTL)
		}
		c.rangeInt(k+"max_tokens", r.MaxTokens, 0, 100_000_000)
		c.rangeInt(k+"max_turns", r.MaxTurns, 0, 1000)
		if d := r.Timeout.D(); d != 0 && (d < time.Minute || d > 24*time.Hour) {
			c.bad(k+"timeout", "%s out of range [1m, 24h]", d)
		}
		if r.Advisor && !modelRE.MatchString(r.AdvisorModel) {
			c.bad(k+"advisor_model", "advisor is on but model %q is invalid", r.AdvisorModel)
		}
		if r.RetryUpgradeModel != "" && !modelRE.MatchString(r.RetryUpgradeModel) {
			c.bad(k+"retry_upgrade_model", "invalid model name %q", r.RetryUpgradeModel)
		}
	}
	return c.errs
}

func validateProject(file string, p *Project) []error {
	c := &checker{file: file}
	c.absPath("repo_path", p.RepoPath, false)
	if p.GitHubRepo != "" && !repoRE.MatchString(p.GitHubRepo) {
		c.bad("github_repo", "want owner/name, got %q", p.GitHubRepo)
	}
	if p.DefaultBranch != "" && !branchRE.MatchString(p.DefaultBranch) || strings.Contains(p.DefaultBranch, "..") {
		c.bad("default_branch", "invalid branch name %q", p.DefaultBranch)
	}
	c.targetBranch(p.TargetBranch)
	c.rangeInt("share", p.Share, 1, 100)
	c.tracking(p)
	c.services(p.Services)
	c.databases(p.Databases)
	c.approvedImages(p.ApprovedImages)
	for i, re := range p.PIIMask {
		if _, err := regexp.Compile(re); err != nil {
			c.bad(fmt.Sprintf("pii_mask[%d]", i), "invalid regular expression: %v", err)
		}
	}
	for i, argv := range p.L0 {
		if len(argv) == 0 || argv[0] == "" {
			c.bad(fmt.Sprintf("l0[%d]", i), "argv must have a program")
		}
	}
	c.profileTables(p)
	c.ciChecks(p.CI)
	for i, g := range p.L0FullOn {
		if g == "" {
			c.bad(fmt.Sprintf("l0_full_on[%d]", i), "empty glob")
		}
	}
	for _, r := range p.PR.BodyAppend {
		if r != '\n' && unicode.IsControl(r) {
			c.bad("pr.body_append", "control character %U (plain text only)", r)
			break
		}
	}
	for i, re := range p.PR.BodyMustMatch {
		if _, err := regexp.Compile(re); err != nil {
			c.bad(fmt.Sprintf("pr.body_must_match[%d]", i), "invalid regular expression: %v", err)
		}
	}
	c.bodyCheck(p)
	c.migrationDirs(p)
	b := p.L0Budget
	if d := b.Timeout.D(); d < time.Second || d > time.Hour {
		c.bad("l0_budget.timeout", "%s out of range [1s, 1h]", d)
	}
	c.rangeInt("l0_budget.gomaxprocs", b.GoMaxProcs, 1, 64)
	for i, v := range p.Access.R1Declared {
		if !hostRE.MatchString(v) {
			c.bad(fmt.Sprintf("access.r1_declared[%d]", i), "invalid host %q: want a host name or *.domain, without scheme, port or path (D-365)", v)
		}
	}
	for i, v := range p.Access.R2Approved {
		if !itemRE.MatchString(v) {
			c.bad(fmt.Sprintf("access.r2_approved[%d]", i), "invalid resource name %q", v)
		}
	}
	c.admission(p)
	c.prod(p)
	c.window(p)
	return c.errs
}

// admission checks admission.rectify_until (D-323): empty, or a YYYY-MM-DD date.
func (c *checker) admission(p *Project) {
	if d := p.Admission.RectifyUntil; d != "" {
		if _, err := time.Parse("2006-01-02", d); err != nil {
			c.bad("admission.rectify_until", "%q is not a YYYY-MM-DD date", d)
		}
	}
}

// tracking checks tracking_only and tracked_branch (D-124 ②).
// targetBranch checks target_branch (D-205): empty, or a valid branch name.
func (c *checker) targetBranch(b string) {
	if b != "" && !branchRE.MatchString(b) || strings.Contains(b, "..") {
		c.bad("target_branch", "invalid branch name %q", b)
	}
}

func (c *checker) tracking(p *Project) {
	switch {
	case p.TrackingOnly && p.TrackedBranch == "":
		c.bad("tracked_branch", "required when tracking_only is true")
	case p.TrackedBranch != "" && !p.TrackingOnly:
		c.bad("tracked_branch", "only meaningful with tracking_only = true")
	case p.TrackedBranch != "" && (!branchRE.MatchString(p.TrackedBranch) || strings.Contains(p.TrackedBranch, "..")):
		c.bad("tracked_branch", "invalid branch name %q", p.TrackedBranch)
	}
}

// ContainerNameRE is a plain docker container name; it cannot start with "-"
// so docker never reads it as an option (D-432). foreman prod log checks it
// again before running docker.
var ContainerNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

func (c *checker) services(list []Service) {
	seen := map[string]bool{}
	for i, s := range list {
		k := fmt.Sprintf("service[%d]", i)
		if !itemRE.MatchString(s.Name) {
			c.bad(k+".name", "invalid name %q", s.Name)
		} else if seen[s.Name] {
			c.bad(k+".name", "duplicate service %q", s.Name)
		}
		seen[s.Name] = true
		c.absPath(k+".log_path", s.LogPath, false)
		switch {
		case s.Container != "" && s.LogPath != "":
			c.bad(k+".container", "set either log_path or container, not both")
		case s.Container != "" && !ContainerNameRE.MatchString(s.Container):
			c.bad(k+".container", "invalid container name %q", s.Container)
		}
	}
}

func (c *checker) databases(list []Database) {
	seen := map[string]bool{}
	for i, d := range list {
		k := fmt.Sprintf("database[%d]", i)
		if !itemRE.MatchString(d.Name) {
			c.bad(k+".name", "invalid name %q", d.Name)
		} else if seen[d.Name] {
			c.bad(k+".name", "duplicate database %q", d.Name)
		}
		seen[d.Name] = true
		if !dbKinds()[d.Kind] {
			c.bad(k+".kind", "invalid kind %q (sqlite, postgres, mysql)", d.Kind)
		}
		c.database(k, d)
	}
}

// database checks access and the credential reference of one [[database]]
// (PR-17): postgres needs dsn_from and may have no path, sqlite needs a path
// and has no dsn_from.
func (c *checker) database(k string, d Database) {
	if d.Access != "ro" && d.Access != "rw" {
		c.bad(k+".access", "required: ro or rw, got %q", d.Access)
	}
	if strings.Contains(d.Path, "://") && strings.Contains(d.Path, "@") {
		c.bad(k+".path", "must not embed credentials")
	}
	switch {
	case d.Kind == "postgres" && d.DSNFrom == nil:
		c.bad(k+".dsn_from", "required for postgres")
	case d.Kind == "postgres":
		c.dsnFrom(k+".dsn_from", *d.DSNFrom)
	case d.DSNFrom != nil:
		c.bad(k+".dsn_from", "only for kind postgres")
	case d.Path == "":
		c.bad(k+".path", "required")
	}
}

// sandbox checks the D-080/D-081 paths; emptiness is reported by
// missingOwnerKeys, existence by the policy self-check at startup.
func (c *checker) sandbox(s Sandbox) {
	c.absPath("sandbox.srt_path", s.SrtPath, false)
	c.absPath("sandbox.srt_sysv_path", s.SrtSysvPath, false)
	c.absPath("sandbox.headless_shell", s.HeadlessShell, false)
	c.absPath("sandbox.node_dir", s.NodeDir, false)
	for i, p := range s.ReadPaths {
		c.absPath(fmt.Sprintf("sandbox.read_paths[%d]", i), p, true)
	}
	for i, p := range s.DenyRoots {
		c.absPath(fmt.Sprintf("sandbox.deny_roots[%d]", i), p, true)
	}
	for i, p := range s.DenyLoopbackPorts {
		c.rangeInt(fmt.Sprintf("sandbox.deny_loopback_ports[%d]", i), p, 1, 65535)
	}
	if s.SessionNice < 0 || s.SessionNice > 19 {
		c.bad("sandbox.session_nice", "must be 0..19 (0 leaves the priority alone)")
	}
	if s.CPUWatchPercent < 0 || s.CPUWatchPercent > 100 {
		c.bad("sandbox.cpu_watch_percent", "must be 0..100 (0 switches the CPU watchdog off)")
	}
	if s.CPUWatchAfter.D() < 0 {
		c.bad("sandbox.cpu_watch_after", "must not be negative (0 switches the CPU watchdog off)")
	}
}

var noreplyRE = regexp.MustCompile(`^[A-Za-z0-9._+-]+@(users\.)?noreply(\.[A-Za-z0-9.-]+)?$`)

func (c *checker) api(a API) {
	if err := CheckLoopbackListen(a.Listen); err != nil {
		c.bad("api.listen", "%v", err)
	}
}

func (c *checker) sessionGit(g SessionGit) {
	if g.Name != "" && (strings.ContainsAny(g.Name, "\n\r\x00") || strings.TrimSpace(g.Name) != g.Name) {
		c.bad("session_git.name", "invalid name")
	}
	if g.Email != "" && !noreplyRE.MatchString(g.Email) {
		c.bad("session_git.email", "must be a noreply address, got %q", g.Email)
	}
}

// profileTables checks [profile.<lang>] (D-135): known languages, non-empty
// argv programs, and no clash with the legacy top-level l0 (= [profile.go] l0).
func (c *checker) profileTables(p *Project) {
	for lang, t := range p.Profile {
		if !ProfileLangs()[lang] {
			c.bad("profile."+lang, "unknown language (known: go, typescript, python, rust)")
			continue
		}
		for name, set := range map[string]*[][]string{"l0": t.L0, "full": t.Full} {
			if set == nil {
				continue
			}
			for i, argv := range *set {
				if len(argv) == 0 || argv[0] == "" {
					c.bad(fmt.Sprintf("profile.%s.%s[%d]", lang, name, i), "argv must have a program")
				}
			}
		}
		for name, dirs := range map[string][]string{"roots": t.Roots, "exclude_roots": t.ExcludeRoots} {
			for i, d := range dirs {
				if d == "" || path.IsAbs(d) || path.Clean(d) != d || d == ".." || strings.HasPrefix(d, "../") {
					c.bad(fmt.Sprintf("profile.%s.%s[%d]", lang, name, i), "must be a clean repository-relative directory (\".\" is the repository root), got %q", d)
				}
			}
		}
		if lang == "go" && t.L0 != nil && len(p.L0) > 0 {
			c.bad("profile.go.l0", "l0 is the same setting (D-135): set only one of l0 and [profile.go] l0")
		}
	}
}

// ProfileLangs are the languages of [profile.<lang>] (D-135, D-346).
func ProfileLangs() map[string]bool {
	return map[string]bool{"go": true, "typescript": true, "python": true, "rust": true}
}

func (c *checker) run(r Run) {
	if d := r.SilentAfter.D(); d != 0 && (d < time.Minute || d > 24*time.Hour) {
		c.bad("run.silent_after", "%s out of range [1m, 24h] (0 switches it off)", d)
	}
	if d := r.SilentBashGrace.D(); d < 0 || d > 24*time.Hour {
		c.bad("run.silent_bash_grace", "%s out of range [0, 24h]", d)
	}
	if d := r.QuotaFallback.D(); d != 0 && (d < time.Minute || d > 24*time.Hour) {
		c.bad("run.quota_fallback", "%s out of range [1m, 24h]", d)
	}
	if d := r.QuotaScarceFor.D(); d < 0 || d > 24*time.Hour {
		c.bad("run.quota_scarce_for", "%s out of range [0, 24h]", d)
	}
	c.rangeInt("run.keep_ok_streams", r.KeepOKStreams, 0, 10_000)
}

func (c *checker) ship(s Ship) {
	for key, v := range map[string]string{"ship.remote": s.Remote, "ship.dev_branch": s.DevBranch, "ship.ci_branch": s.CIBranch,
		"ship.workflow": s.Workflow, "ship.advisor_model": s.AdvisorModel} {
		if v == "" || strings.ContainsAny(v, " \t\n\r\x00") {
			c.bad(key, "%q must be non-empty without whitespace", v)
		}
	}
	if s.DevBranch == s.CIBranch {
		c.bad("ship.ci_branch", "must differ from ship.dev_branch")
	}
	if s.DevBranch == "main" || s.CIBranch == "main" {
		c.bad("ship.dev_branch", "ship never pushes main")
	}
	for key, d := range map[string]time.Duration{"ship.ci_poll": s.CIPoll.D(), "ship.ci_timeout": s.CITimeout.D(),
		"ship.verify_timeout": s.VerifyTimeout.D(), "ship.advisor_timeout": s.AdvisorTimeout.D()} {
		if d <= 0 || d > 24*time.Hour {
			c.bad(key, "%s out of range (0, 24h]", d)
		}
	}
}

// polls checks the GitHub poll intervals of a waiting step (D-362).
func (c *checker) polls(p Pipeline) {
	for _, x := range []struct {
		key string
		v   Duration
	}{{"pipeline.poll_interval", p.PollInterval}, {"pipeline.poll_slow_interval", p.PollSlowInterval}} {
		if v := x.v.D(); v < time.Second || v > time.Hour {
			c.bad(x.key, "%s out of range [1s, 1h]", v)
		}
	}
	if v := p.BasePollInterval.D(); v < time.Minute || v > 24*time.Hour {
		c.bad("pipeline.base_poll_interval", "%s out of range [1m, 24h]", v)
	}
	if p.PollSlowInterval.D() < p.PollInterval.D() {
		c.bad("pipeline.poll_slow_interval", "must not be below poll_interval")
	}
	if p.PollSlowAfter.D() < 0 {
		c.bad("pipeline.poll_slow_after", "must not be negative")
	}
}

func (c *checker) deadlines(d Deadlines) {
	for _, x := range []struct {
		key string
		v   Duration
	}{{"deadlines.queued_alert", d.QueuedAlert},
		{"deadlines.ask_reminder", d.AskReminder}, {"deadlines.parked_reminder", d.ParkedReminder}} {
		if v := x.v.D(); v < time.Minute || v > 30*24*time.Hour {
			c.bad(x.key, "%s out of range [1m, 720h]", v)
		}
	}
	if _, err := d.InfraLadder(); err != nil {
		c.bad("deadlines.infra_backoff", "%v", err)
	}
}

func (c *checker) bodyCheck(p *Project) {
	if len(p.PR.BodyCheck) > 0 && p.PR.BodyCheck[0] == "" {
		c.bad("pr.body_check", "argv must have a program")
	}
	if len(p.PR.BodyDerive) > 0 && p.PR.BodyDerive[0] == "" {
		c.bad("pr.body_derive", "argv must have a program")
	}
}

// ciChecks checks the [[ci]] entries (D-167): a unique name and at most one of
// l0, same_as and waive.
func (c *checker) ciChecks(ci []CICheck) {
	seen := map[string]bool{}
	for i, e := range ci {
		key := fmt.Sprintf("ci[%d]", i)
		switch {
		case e.Name == "":
			c.bad(key+".name", "required")
		case seen[e.Name]:
			c.bad(key+".name", "duplicate check name %q", e.Name)
		}
		seen[e.Name] = true
		set := 0
		for _, argv := range [][]string{e.L0, e.SameAs} {
			if len(argv) > 0 {
				set++
				if argv[0] == "" {
					c.bad(key, "argv must have a program")
				}
			}
		}
		if e.Waive != "" {
			set++
		}
		if set > 1 {
			c.bad(key, "set at most one of l0, same_as and waive")
		}
		c.ciKeys(key, e)
	}
}

// ciKeys checks what D-192 added to a [[ci]] row: the workflow/job/step key
// chain and the waive expiry (a date, and only on a waive).
func (c *checker) ciKeys(key string, e CICheck) {
	if e.Step != "" && e.Job == "" {
		c.bad(key+".step", "needs job")
	}
	if e.Job != "" && e.Workflow == "" {
		c.bad(key+".job", "needs workflow")
	}
	if e.WaiveUntil == "" {
		return
	}
	if strings.TrimSpace(e.Waive) == "" {
		c.bad(key+".waive_until", "needs a waive reason")
	} else if _, err := time.Parse(time.DateOnly, e.WaiveUntil); err != nil {
		c.bad(key+".waive_until", "must be a date like 2026-12-31")
	}
}

// migrationDirs checks pr.migration_dirs: repository-relative directories only (D-235).
func (c *checker) migrationDirs(p *Project) {
	for i, d := range p.PR.MigrationDirs {
		if d == "" || filepath.IsAbs(d) || strings.HasPrefix(path.Clean(d), "..") {
			c.bad(fmt.Sprintf("pr.migration_dirs[%d]", i), "must be a non-empty path relative to the repository")
		}
	}
}

// CheckHeadlessShell refuses a sandbox.headless_shell (D-524) that is not an
// executable regular file; "" is the feature off. The daemon calls it at start,
// where the file system is the real one (Load itself never touches it).
func CheckHeadlessShell(sh string) error {
	if sh == "" {
		return nil
	}
	if st, err := os.Stat(sh); err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("runtime.toml: sandbox.headless_shell %q is not an executable file (D-524)", sh)
	}
	return nil
}

// models checks [models] (D-582): an id is one token; empty means not set.
func (c *checker) models(m ModelMap) {
	for k, v := range map[string]string{"opus": m.Opus, "sonnet": m.Sonnet, "haiku": m.Haiku} {
		if strings.IndexFunc(v, unicode.IsSpace) >= 0 {
			c.bad("models."+k, "model id %q must be one token without whitespace (D-582)", v)
		}
	}
}
