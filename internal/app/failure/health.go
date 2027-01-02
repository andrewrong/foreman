package failure

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/spec/model"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// HealthEvery is the minimum distance between two health checks of a project
// (D-104: at most one per day).
const HealthEvery = 24 * time.Hour

// healthLogLines is how many lines of the failing log `foreman status` shows.
const healthLogLines = 6

// retriesPerDay is limits.infra (D-153).
const retriesPerDay = 4

// HealthRecord is what is kept of a project's last health check, in the meta
// table of global.db under health/<project>, so a restart does not unblock an
// unhealthy project without a new check.
type HealthRecord struct {
	Head   string `json:"head"`
	At     string `json:"at"` // RFC 3339, UTC
	Config string `json:"config"`
	OK     bool   `json:"ok"`
	// Env is true when the failure is environment-class (D-105 1): only that
	// closes the code gate.
	Env bool `json:"env,omitempty"`
	// TimedOut and Killed: see stagecheck.Health (D-694).
	TimedOut time.Duration `json:"timed_out,omitempty"`
	Killed   bool          `json:"killed,omitempty"`
	// Retries counts the same-head checks of a failure made on RetryDay (D-694).
	Retries  int    `json:"retries,omitempty"`
	RetryDay string `json:"retry_day,omitempty"`
	// EnvSig is the environment signature behind Env (D-320), "" when unknown.
	EnvSig  string   `json:"env_sig,omitempty"`
	Command []string `json:"command,omitempty"`
	Detail  string   `json:"detail,omitempty"`
	LogTail string   `json:"log_tail,omitempty"`
	// Toolchain is the hash of the toolchain files at Head (D-384); a different
	// one makes the project's preflight run again.
	Toolchain string `json:"toolchain,omitempty"`
	// Failing are the project's own tests that failed, when the failure is not
	// environment-class (D-676: `foreman status` names them).
	Failing []stagecheck.PkgFailure `json:"failing,omitempty"`
	// Version is the foreman version the record was made with (D-411); a record
	// without one counts as made by another version.
	Version string `json:"version,omitempty"`
	// Reduced: suites were left to CI, whose verdict on Head is not in, so this
	// is no pass of the whole suite; Unproven says why a suite ran here (D-732).
	Reduced  bool     `json:"reduced,omitempty"`
	Unproven []string `json:"unproven,omitempty"`
	// Uncapped is the command whose node tests foreman could not cap (D-735).
	Uncapped string `json:"uncapped,omitempty"`
}

// Health is the D-104 state of one project. The scheduler asks Open
// before it dispatches a code step; the daemon loop asks due and calls check.
type Health struct {
	DB      *sqlite.DB
	Clock   clock.Clock
	Project string
	// config identifies what a verdict was reached with (the l0 commands, the
	// loopback switch and the foreman version); a different one is checked again.
	Config string
	// Version is the running foreman version (D-411); "" means Version().
	Version string
	// Head returns the default branch head that is ready to check: its cache is
	// warmed (or the warm-up of that very head failed). ok is false when there
	// is none yet.
	Head func(ctx context.Context) (sha string, ok bool, err error)
	// Run checks out sha and runs the project's l0 on it.
	Run func(ctx context.Context, sha string) (stagecheck.Health, error)
	// Enabled is false for a project without l0 commands.
	Enabled bool
	// Issues is the foreman issue log an environment failure is appended to
	// (D-105 1); nil in tests that do not look at it.
	Issues *IssueLog
	// Broken leaves the window note of tests failing on the base (D-682).
	Broken *BrokenBase
	// OnEnv is told of an environment-class failure (D-110 1); nil in tests.
	OnEnv func()
	// Toolchain returns the hash of the toolchain files (mise.toml, lock files)
	// at sha (D-384); nil leaves the preflight to the head and daily triggers.
	Toolchain func(ctx context.Context, sha string) string
	// OnFail is told once per distinct environment failure (D-384): the first
	// failing preflight, not each repeat of it after a restart or a new head.
	OnFail func(ctx context.Context, rec HealthRecord)

	mu      sync.Mutex
	rec     *HealthRecord
	checked bool   // a check ran in this process: the first tick after a start has none
	tcSha   string // memo of Toolchain for tcSha
	tcVal   string
}

func healthKey(project string) string { return "health/" + project }

// HealthConfig is the identity of the settings a verdict depends on: the l0
// commands, the language profiles, the project's [profile.<lang>] and [[ci]]
// overrides, the loopback and SysV IPC switches, sandbox identifies the
// sandbox runtime L0 executes in (D-314: node_dir, srt paths, base PATH, values
// only) and the foreman version. encoding/json writes map keys sorted, so the
// same settings always give the same identity.
func HealthConfig(l0 [][]string, localBind, sysvIPC bool, profiles []model.Profile, override map[string]model.ProfileOverride, sandbox string) string {
	raw, _ := json.Marshal(struct {
		L0        [][]string
		LocalBind bool
		SysvIPC   bool
		Profiles  []model.Profile
		Override  map[string]model.ProfileOverride
		Sandbox   string
		Version   string
	}{l0, localBind, sysvIPC, profiles, override, sandbox, Version()})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// Version is the module version or VCS revision this binary was built from.
func Version() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	v := bi.Main.Version
	for _, s := range bi.Settings {
		if s.Key == "vcs.revision" {
			v += "+" + s.Value
		}
	}
	return v
}

// Load reads the persisted record; a missing one means never checked.
func (h *Health) Load(ctx context.Context) error {
	var raw string
	err := h.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, healthKey(h.Project)).Scan(&raw)
	})
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	var rec HealthRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return nil // unreadable: as if never checked
	}
	h.mu.Lock()
	h.rec = &rec
	h.mu.Unlock()
	return nil
}

func (h *Health) save(ctx context.Context, rec HealthRecord) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := h.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value`, healthKey(h.Project), string(raw))
		return err
	}); err != nil {
		return err
	}
	h.mu.Lock()
	h.rec = &rec
	h.mu.Unlock()
	return nil
}

// Open is the scheduler's gate (sched.Project.CodeOpen): false while the last
// health check of the project failed with an environment-class failure. A
// failure of the project's own tests leaves it open (D-105 2); it is only
// reported (D-676).
func (h *Health) Open() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rec == nil || h.rec.OK || !h.rec.Env
}

// PassedAt reports whether the health record says that sha passed within the
// last day (D-105 3: the baseline comparison is then not needed).
func (h *Health) PassedAt(sha string) bool {
	h.mu.Lock()
	rec := h.rec
	h.mu.Unlock()
	if rec == nil || !rec.OK || rec.Reduced || rec.Head != sha {
		return false
	}
	at, err := time.Parse(time.RFC3339, rec.At)
	return err == nil && h.Clock.Now().Sub(at) < HealthEvery
}

// Due reports whether a check should start now, and for which head: once per
// head and at most once a day, except that a project never checked, or last
// checked under other settings, is checked at once; after a daemon start only
// a new foreman version or an unhealthy last verdict adds a check (D-411).
func (h *Health) Due(ctx context.Context) (string, bool, error) {
	if !h.Enabled {
		return "", false, nil
	}
	sha, ok, err := h.Head(ctx)
	if err != nil || !ok {
		return "", false, err
	}
	h.mu.Lock()
	rec := h.rec
	h.mu.Unlock()
	h.mu.Lock()
	first := !h.checked
	h.mu.Unlock()
	switch {
	case rec == nil || rec.Config != h.Config:
		return sha, true, nil
	case first && (!rec.OK || rec.Version != h.version()):
		// First tick after a start (D-384, D-411): the environment may have
		// changed while foremand was down. Forced only where it can matter: a
		// new foreman version, or a project that was not healthy.
		return sha, true, nil
	case h.Toolchain != nil && h.toolchainAt(ctx, sha) != rec.Toolchain:
		return sha, true, nil
	case rec.Head == sha && rec.Reduced: // D-732: CI's verdict of this head is still missing
		at, err := time.Parse(time.RFC3339, rec.At)
		if err == nil && h.Clock.Now().Sub(at) < HealthEvery {
			return "", false, nil
		}
		return sha, true, nil
	case rec.Head == sha:
		if h.retryDue(*rec) {
			return sha, true, nil
		}
		return "", false, nil
	case !rec.OK:
		// An unhealthy project is checked again on every new head, so a fix on
		// the default branch lifts the gate without waiting a day.
		return sha, true, nil
	}
	at, err := time.Parse(time.RFC3339, rec.At)
	if err == nil && h.Clock.Now().Sub(at) < HealthEvery {
		return "", false, nil
	}
	return sha, true, nil
}

// retryDue reports whether an environment or timeout failure is to be checked
// again on its unchanged head (D-694): after the infra backoff (D-153: 1m, 5m,
// 15m, 30m), at most retriesPerDay times a UTC day, so a one-off heals itself.
func (h *Health) retryDue(rec HealthRecord) bool {
	now := h.Clock.Now().UTC()
	n := rec.retries(now)
	at, err := time.Parse(time.RFC3339, rec.At)
	return rec.Env && !rec.OK && n < retriesPerDay && (err != nil || now.Sub(at) >= blueprint.Backoff(n+1))
}

// retries are the same-head checks already made on the day of now.
func (r HealthRecord) retries(now time.Time) int {
	if r.RetryDay != now.UTC().Format(time.DateOnly) {
		return 0
	}
	return r.Retries
}

// cut reports a command ended by its time limit or a signal (D-694): no
// evidence against the machine, so the global breaker is not told.
func (r HealthRecord) cut() bool { return r.TimedOut > 0 || r.Killed }

// cause says why the command failed, from the structured verdict alone.
func (r HealthRecord) cause() string {
	switch {
	case r.TimedOut > 0:
		return fmt.Sprintf("超过时限 %s 被终止（l0_budget.timeout）", r.TimedOut)
	case r.Killed:
		return "进程被信号杀掉"
	}
	return r.Detail
}

// version is the foreman version records are made with.
func (h *Health) version() string {
	if h.Version != "" {
		return h.Version
	}
	return Version()
}

// Check runs the health check of sha and records the verdict. An error means
// no verdict could be made; nothing is recorded and a later tick retries.
func (h *Health) Check(ctx context.Context, sha string) (HealthRecord, error) {
	res, err := h.Run(ctx, sha)
	if err == nil {
		err = ctx.Err() // a check cut short by shutdown is no verdict
	}
	if err != nil {
		return HealthRecord{}, err
	}
	prev := h.Last()
	rec := HealthRecord{Head: sha, At: h.Clock.Now().UTC().Format(time.RFC3339), Config: h.Config, Version: h.version(), OK: res.OK,
		Command: res.Command, Detail: res.Detail, LogTail: res.LogTail, Env: !res.OK && res.Env, EnvSig: res.EnvSig}
	if !rec.OK && !rec.Env {
		rec.Failing = res.Failing
	}
	rec.TimedOut, rec.Killed = res.TimedOut, res.Killed
	rec.Reduced, rec.Unproven, rec.Uncapped = res.Reduced, res.Left.Unproven, res.Uncapped
	if now := h.Clock.Now(); prev != nil && rec.Env {
		rec.RetryDay, rec.Retries = now.UTC().Format(time.DateOnly), prev.retries(now)
		if prev.Env && prev.Head == sha {
			rec.Retries++
		}
	}
	if h.Toolchain != nil {
		rec.Toolchain = h.toolchainAt(ctx, sha)
	}
	if err := h.save(ctx, rec); err != nil {
		return rec, err
	}
	h.mu.Lock()
	h.checked = true
	h.mu.Unlock()
	if rec.Env && h.OnFail != nil && (prev == nil || !prev.Env || failKey(*prev) != failKey(rec)) {
		h.OnFail(ctx, rec)
	}
	h.route(rec)
	switch {
	case rec.OK && rec.Reduced: // nothing is known of the suites left to CI
	case rec.OK:
		h.Broken.Passed(ctx)
	case !rec.Env: // let through (Open): somebody has to be told (D-682)
		fails := rec.Failing
		if len(fails) == 0 {
			fails = commandItem(rec.Command)
		}
		h.Broken.Failed(ctx, rec.Head, fails)
	}
	return rec, nil
}

// route hands an environment failure to its handlers (D-105): the breaker and
// the issue log. It cannot change the verdict; its errors are not returned.
func (h *Health) route(rec HealthRecord) {
	if rec.OK || !rec.Env {
		return
	}
	if h.OnEnv != nil && !rec.cut() {
		h.OnEnv()
	}
	if h.Issues == nil {
		return
	}
	why := rec.Detail
	if rec.EnvSig != "" {
		why = rec.EnvSig
	}
	_ = h.Issues.Add(IssueEntry{Project: h.Project, Where: "health", Class: ClassEnv, Command: strings.Join(rec.Command, " "),
		Head: rec.Head, Reason: why, Log: LogLines(rec.LogTail)})
}

// Lines is the `foreman status` text of an unhealthy project (Chinese, for
// the owner); nil when the project is healthy or not checked.
func (h *Health) Lines() []string {
	h.mu.Lock()
	rec := h.rec
	h.mu.Unlock()
	if rec == nil {
		return nil
	}
	var unproven []string
	for _, why := range rec.Unproven {
		unproven = append(unproven, fmt.Sprintf("项目 %s：%s；合并检查和体检仍在本机跑整套测试", h.Project, why))
	}
	if rec.OK || !rec.Env {
		return unproven
	}
	short := rec.Head
	if len(short) > 7 {
		short = short[:7]
	}
	why := strings.Join(rec.Command, " ")
	if why == "" {
		why = "（无命令信息）"
	}
	if c := rec.cause(); c != "" {
		why += "：" + c
	}
	out := []string{fmt.Sprintf("项目 %s 体检未通过（%s）：%s", h.Project, short, why)}
	tail := strings.Split(strings.TrimRight(rec.LogTail, "\n"), "\n")
	if len(tail) > healthLogLines {
		tail = tail[len(tail)-healthLogLines:]
	}
	for _, l := range tail {
		if l != "" {
			out = append(out, "  "+l)
		}
	}
	return append(append(out, "  该项目暂停派发新的 code 会话，下次体检通过后恢复"), unproven...)
}

// Last returns a copy of the last verdict; nil when the project was never checked.
func (h *Health) Last() *HealthRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.rec == nil {
		return nil
	}
	r := *h.rec
	return &r
}

// toolchainAt is Toolchain memoised for the last sha: Due asks on every tick.
func (h *Health) toolchainAt(ctx context.Context, sha string) string {
	h.mu.Lock()
	if h.tcSha == sha {
		v := h.tcVal
		h.mu.Unlock()
		return v
	}
	h.mu.Unlock()
	v := h.Toolchain(ctx, sha)
	h.mu.Lock()
	h.tcSha, h.tcVal = sha, v
	h.mu.Unlock()
	return v
}

// failKey identifies an environment failure across heads: the command and the
// signature (or, without one, the detail).
func failKey(r HealthRecord) string {
	why := r.EnvSig
	if why == "" {
		why = r.Detail
	}
	return strings.Join(r.Command, " ") + "\x00" + why
}
