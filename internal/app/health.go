package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// healthEvery is the minimum distance between two health checks of a project
// (D-104: at most one per day).
const healthEvery = 24 * time.Hour

// healthLogLines is how many lines of the failing log `foreman status` shows.
const healthLogLines = 6

// healthRecord is what is kept of a project's last health check, in the meta
// table of global.db under health/<project>, so a restart does not unblock an
// unhealthy project without a new check.
type healthRecord struct {
	Head   string `json:"head"`
	At     string `json:"at"` // RFC 3339, UTC
	Config string `json:"config"`
	OK     bool   `json:"ok"`
	// Env is true when the failure is environment-class (D-105 1): only that
	// closes the code gate.
	Env     bool     `json:"env,omitempty"`
	Command []string `json:"command,omitempty"`
	Detail  string   `json:"detail,omitempty"`
	LogTail string   `json:"log_tail,omitempty"`
}

// projectHealth is the D-104 state of one project. The scheduler asks Open
// before it dispatches a code step; the daemon loop asks due and calls check.
type projectHealth struct {
	db      *sqlite.DB
	clock   clock.Clock
	project string
	// config identifies what a verdict was reached with (the l0 commands, the
	// loopback switch and the foreman version); a different one is checked again.
	config string
	// head returns the default branch head that is ready to check: its cache is
	// warmed (or the warm-up of that very head failed). ok is false when there
	// is none yet.
	head func(ctx context.Context) (sha string, ok bool, err error)
	// run checks out sha and runs the project's l0 on it.
	run func(ctx context.Context, sha string) (stagecheck.Health, error)
	// enabled is false for a project without l0 commands.
	enabled bool
	// issues is the foreman issue log an environment failure is appended to
	// (D-105 1); nil in tests that do not look at it.
	issues *failure.IssueLog
	// repair routes the failing tests of a non-environment failure to a repair
	// requirement (D-105 2); nil switches it off.
	repair func(ctx context.Context, step string, fs []stagecheck.PkgFailure) bool
	// onEnv is told of an environment-class failure (D-110 1); nil in tests.
	onEnv func()

	mu  sync.Mutex
	rec *healthRecord
}

func healthKey(project string) string { return "health/" + project }

// healthConfig is the identity of the settings a verdict depends on.
func healthConfig(l0 [][]string, localBind bool) string {
	raw, _ := json.Marshal(struct {
		L0        [][]string
		LocalBind bool
		Version   string
	}{l0, localBind, foremanVersion()})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// foremanVersion is the module version or VCS revision this binary was built from.
func foremanVersion() string {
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

// load reads the persisted record; a missing one means never checked.
func (h *projectHealth) load(ctx context.Context) error {
	var raw string
	err := h.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, healthKey(h.project)).Scan(&raw)
	})
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	var rec healthRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return nil // unreadable: as if never checked
	}
	h.mu.Lock()
	h.rec = &rec
	h.mu.Unlock()
	return nil
}

func (h *projectHealth) save(ctx context.Context, rec healthRecord) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := h.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value`, healthKey(h.project), string(raw))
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
// failure of the project's own tests leaves it open (D-105 2): a repair
// requirement is submitted for it instead.
func (h *projectHealth) Open() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rec == nil || h.rec.OK || !h.rec.Env
}

// passedAt reports whether the health record says that sha passed within the
// last day (D-105 3: the baseline comparison is then not needed).
func (h *projectHealth) passedAt(sha string) bool {
	h.mu.Lock()
	rec := h.rec
	h.mu.Unlock()
	if rec == nil || !rec.OK || rec.Head != sha {
		return false
	}
	at, err := time.Parse(time.RFC3339, rec.At)
	return err == nil && h.clock.Now().Sub(at) < healthEvery
}

// healthRunID is the Run id of every health check. The short TMPDIR's tag
// comes from the run directory (health/<project>), so one short id serves all
// projects and stays within the 32-byte TMPDIR limit (D-102).
const healthRunID = "hc"

// due reports whether a check should start now, and for which head: once per
// head and at most once a day, except that a project never checked, or last
// checked under other settings, is checked at once.
func (h *projectHealth) due(ctx context.Context) (string, bool, error) {
	if !h.enabled {
		return "", false, nil
	}
	sha, ok, err := h.head(ctx)
	if err != nil || !ok {
		return "", false, err
	}
	h.mu.Lock()
	rec := h.rec
	h.mu.Unlock()
	switch {
	case rec == nil || rec.Config != h.config:
		return sha, true, nil
	case rec.Head == sha:
		return "", false, nil
	case !rec.OK:
		// An unhealthy project is checked again on every new head, so a fix on
		// the default branch lifts the gate without waiting a day.
		return sha, true, nil
	}
	at, err := time.Parse(time.RFC3339, rec.At)
	if err == nil && h.clock.Now().Sub(at) < healthEvery {
		return "", false, nil
	}
	return sha, true, nil
}

// check runs the health check of sha and records the verdict. An error means
// no verdict could be made; nothing is recorded and a later tick retries.
func (h *projectHealth) check(ctx context.Context, sha string) (healthRecord, error) {
	res, err := h.run(ctx, sha)
	if err == nil {
		err = ctx.Err() // a check cut short by shutdown is no verdict
	}
	if err != nil {
		return healthRecord{}, err
	}
	rec := healthRecord{Head: sha, At: h.clock.Now().UTC().Format(time.RFC3339), Config: h.config, OK: res.OK,
		Command: res.Command, Detail: res.Detail, LogTail: res.LogTail, Env: !res.OK && res.Env}
	if err := h.save(ctx, rec); err != nil {
		return rec, err
	}
	h.route(ctx, rec, res)
	return rec, nil
}

// route hands a failed verdict to its handler (D-105): an environment failure
// to the issue log, failing tests of the project itself to a repair
// requirement. Neither can change the verdict; their errors are not returned.
func (h *projectHealth) route(ctx context.Context, rec healthRecord, res stagecheck.Health) {
	switch {
	case rec.OK:
	case rec.Env:
		if h.onEnv != nil {
			h.onEnv()
		}
		if h.issues != nil {
			why := rec.Detail
			if sig := stagecheck.EnvSignature(rec.LogTail); sig != "" {
				why = sig
			}
			_ = h.issues.Add(failure.IssueEntry{Project: h.project, Where: "health", Class: failure.ClassEnv, Command: strings.Join(rec.Command, " "),
				Head: rec.Head, Reason: why, Log: failure.LogLines(rec.LogTail)})
		}
	case h.repair != nil && len(res.Failing) > 0:
		h.repair(ctx, "", res.Failing)
	}
}

// lines is the `foreman status` text of an unhealthy project (Chinese, for
// the owner); nil when the project is healthy or not checked.
func (h *projectHealth) lines() []string {
	h.mu.Lock()
	rec := h.rec
	h.mu.Unlock()
	if rec == nil || rec.OK || !rec.Env {
		return nil
	}
	short := rec.Head
	if len(short) > 7 {
		short = short[:7]
	}
	why := strings.Join(rec.Command, " ")
	if why == "" {
		why = "（无命令信息）"
	}
	if rec.Detail != "" {
		why += "：" + rec.Detail
	}
	out := []string{fmt.Sprintf("项目 %s 体检未通过（%s）：%s", h.project, short, why)}
	tail := strings.Split(strings.TrimRight(rec.LogTail, "\n"), "\n")
	if len(tail) > healthLogLines {
		tail = tail[len(tail)-healthLogLines:]
	}
	for _, l := range tail {
		if l != "" {
			out = append(out, "  "+l)
		}
	}
	return append(out, "  该项目暂停派发新的 code 会话，下次体检通过后恢复")
}

// HealthLines are the unhealthy projects' status lines, for `foreman status`.
func (a *App) HealthLines() []string {
	var out []string
	for _, p := range a.Projects {
		if p.health != nil {
			out = append(out, p.health.lines()...)
		}
	}
	return out
}

// HealthTick starts at most one project health check (D-104), and only when
// no session and no L0 run is active; otherwise a later tick retries. It
// reports whether a check ran. A failing check is logged to out and gates the
// project's code steps; nothing is sent to the owner.
func (a *App) HealthTick(ctx context.Context, out io.Writer) bool {
	if a.breaker != nil && a.breaker.Halted() {
		return false // a health check is an L0 run (D-110 1)
	}
	for _, p := range a.Projects {
		if p.health == nil {
			continue
		}
		sha, due, err := p.health.due(ctx)
		if err != nil {
			a.say(out, fmt.Sprintf("health %s: %v", p.ProjectID, err), "project", p.ProjectID, "error", err.Error())
			continue
		}
		if !due {
			continue
		}
		if idle, err := a.Sched.Idle(ctx); err != nil || !idle {
			return false
		}
		rec, err := p.health.check(ctx, sha)
		switch {
		case err != nil:
			a.say(out, fmt.Sprintf("health %s: check of %s not made: %v", p.ProjectID, short12(sha), err), "project", p.ProjectID, "head", sha, "error", err.Error())
		case rec.OK:
			a.say(out, fmt.Sprintf("health %s: ok at %s", p.ProjectID, short12(sha)), "project", p.ProjectID, "head", sha, "ok", true)
		default:
			a.say(out, fmt.Sprintf("health %s: FAILED at %s: %s\n%s", p.ProjectID, short12(sha), strings.Join(rec.Command, " "), rec.LogTail),
				"project", p.ProjectID, "head", sha, "ok", false, "command", strings.Join(rec.Command, " "))
		}
		return err == nil
	}
	return false
}

// startHealth runs HealthTick in the background (an L0 run takes minutes and
// must not stall the heartbeat); at most one runs at a time. ctx is the
// daemon's own: shutdown cancels the check and nothing is recorded.
func (a *App) startHealth(ctx context.Context, out io.Writer) {
	if !a.healthBusy.CompareAndSwap(false, true) {
		return
	}
	a.healthWG.Add(1)
	go func() {
		defer a.healthWG.Done()
		defer a.healthBusy.Store(false)
		a.HealthTick(ctx, out)
	}()
}

func short12(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// newHealthRunner builds the run function of a project: the check stage's
// sandbox environment, a clean checkout of the head in <home>/health/<project>.
func newHealthRunner(home, project string, p *Project, c checkStage) func(context.Context, string) (stagecheck.Health, error) {
	return func(ctx context.Context, sha string) (stagecheck.Health, error) {
		if err := p.Integ.SyncFromMirror(ctx); err != nil {
			return stagecheck.Health{}, fmt.Errorf("sync integration dir: %w", err)
		}
		dir := filepath.Join(home, "health", project)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return stagecheck.Health{}, err
		}
		env := stagecheck.Env{Integ: c.integ, Launcher: c.launcher, Policy: c.policy, Toolchain: c.toolchain, Forbidden: c.forbidden}
		return stagecheck.RunHealth(ctx, env, stagecheck.HealthRequest{RunID: healthRunID, Head: sha, RunDir: dir, Commands: c.l0})
	}
}

// readyHead is projectHealth.head over the mirror: the default branch head
// once the cache warm-up of that head is over (D-088), whatever its outcome.
func (p *Project) readyHead(ctx context.Context) (string, bool, error) {
	def, err := p.Mirror.DefaultBranch(ctx)
	if err != nil {
		return "", false, err
	}
	sha, err := p.Mirror.BranchSHA(ctx, def)
	if err != nil {
		return "", false, err
	}
	return sha, launch.WarmedCommit(p.CacheDir) == sha || p.warmFailed.Load() == sha, nil
}
