package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// The global circuit breaker (D-110 1). A failure that is foreman's own and
// not a project's (the model token no longer works, the sandbox is broken)
// would otherwise be retried by every project in turn. Two things trip it:
// a model-authentication failure at once, and environment-class failures
// (D-105) of two distinct projects within breakerEnvWindow. While it is
// tripped the scheduler starts no new session and no L0 for any project;
// what runs is not interrupted. It is cleared by `foreman resume-all`, or by
// a daemon that starts with another version or configuration.

const (
	breakerKey         = "breaker"
	breakerEnvWindow   = 30 * time.Minute
	breakerEnvProjects = 2
	// issueClassBreaker is the class of the issue-log entry of a trip.
	issueClassBreaker = "breaker"
)

// authSignature is one fragment of a session's final result that means the
// model credential does not work.
type authSignature struct {
	name string
	re   *regexp.Regexp
}

// authSignatures is the table of model-authentication failures. It is kept
// small on purpose; matching is case-insensitive, and 401 only as a whole
// number so that "4011 lines" does not trip it.
func authSignatures() []authSignature {
	return []authSignature{
		{"Not logged in", regexp.MustCompile(`(?i)not logged in`)},
		{"401", regexp.MustCompile(`\b401\b`)},
		{"invalid api key", regexp.MustCompile(`(?i)invalid api key`)},
		{"authentication_error", regexp.MustCompile(`(?i)authentication_error`)},
	}
}

// authFailure returns the signature the final result of the session in
// runDir matches, "" when it ended normally or failed otherwise. The final
// result is the last "result" line of the model stream in stdout.log.
func authFailure(runDir string) string {
	f, err := os.Open(filepath.Join(runDir, "stdout.log"))
	if err != nil {
		return ""
	}
	defer f.Close()
	sum := api.Collect(claude.ParseStream(f), nil)
	if sum.Result == nil || !sum.Result.IsError {
		return ""
	}
	for _, s := range authSignatures() {
		if s.re.MatchString(sum.Result.Text) {
			return s.name
		}
	}
	return ""
}

// tripRecord is what meta keeps while the breaker is tripped: why, when, and
// under which foreman version and configuration, so that a daemon with
// another one starts closed.
type tripRecord struct {
	Reason  string `json:"reason"`
	At      string `json:"at"` // RFC 3339, UTC
	Version string `json:"version"`
	Config  string `json:"config"`
}

type breaker struct {
	db     *sqlite.DB // global.db
	clock  clock.Clock
	issues *issueLog
	// version and config identify this daemon start. config covers the
	// per-project settings, never a token: fixing a token alone needs resume-all.
	version, config string
	logf            func(format string, args ...any)

	mu  sync.Mutex
	rec *tripRecord
	env map[string]time.Time // project -> its latest environment-class failure
}

func newBreaker(db *sqlite.DB, clk clock.Clock, issues *issueLog, version, config string) *breaker {
	return &breaker{db: db, clock: clk, issues: issues, version: version, config: config, env: map[string]time.Time{}}
}

// breakerConfig is the identity of the settings of every project.
func breakerConfig(cfg Config) string {
	var parts []string
	for _, pc := range cfg.projectConfigs() {
		parts = append(parts, pc.Name+"="+healthConfig(pc.L0, pc.LocalBind))
	}
	slices.Sort(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, ";")))
	return hex.EncodeToString(sum[:8])
}

// load reads a persisted trip. A trip made under another version or
// configuration is cleared: whatever caused it may be fixed. It reports
// whether it cleared one.
func (b *breaker) load(ctx context.Context) (cleared bool, err error) {
	var raw string
	err = b.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, breakerKey).Scan(&raw)
	})
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var rec tripRecord
	if json.Unmarshal([]byte(raw), &rec) != nil {
		return false, nil
	}
	if rec.Version != b.version || rec.Config != b.config {
		return true, b.forget(ctx)
	}
	b.mu.Lock()
	b.rec = &rec
	b.mu.Unlock()
	return false, nil
}

func (b *breaker) forget(ctx context.Context) error {
	return b.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM meta WHERE key = ?`, breakerKey)
		return err
	})
}

// halted is sched.Deps.Halted: true while tripped.
func (b *breaker) halted() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.rec != nil
}

// reason is the Chinese cause for `foreman status`; "" when not tripped.
func (b *breaker) reason() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.rec == nil {
		return ""
	}
	return b.rec.Reason
}

// trip opens the breaker once: persisted, and one entry in the issue log.
// Nothing is sent to the owner.
func (b *breaker) trip(reason string) {
	b.mu.Lock()
	if b.rec != nil {
		b.mu.Unlock()
		return
	}
	rec := tripRecord{Reason: reason, At: b.clock.Now().UTC().Format(time.RFC3339), Version: b.version, Config: b.config}
	b.rec = &rec
	b.mu.Unlock()
	raw, _ := json.Marshal(rec)
	err := b.db.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), `INSERT INTO meta (key, value) VALUES (?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value`, breakerKey, string(raw))
		return err
	})
	if err != nil && b.logf != nil {
		b.logf("breaker: persist trip: %v", err)
	}
	if b.issues != nil {
		_ = b.issues.add(issueEntry{Project: "*", Where: "breaker", Class: issueClassBreaker, Head: rec.At, Reason: reason})
	}
}

// envFailure notes an environment-class failure (D-105) of project, and trips
// when two distinct projects have one within breakerEnvWindow.
func (b *breaker) envFailure(project string) {
	now := b.clock.Now()
	b.mu.Lock()
	b.env[project] = now
	var hit []string
	for p, at := range b.env {
		if now.Sub(at) <= breakerEnvWindow {
			hit = append(hit, p)
		}
	}
	b.mu.Unlock()
	if len(hit) >= breakerEnvProjects {
		slices.Sort(hit)
		b.trip(fmt.Sprintf("%d 分钟内项目 %s 都出现环境类失败", int(breakerEnvWindow/time.Minute), strings.Join(hit, "、")))
	}
}

// sessionEnded looks at a session that has ended for a model-authentication
// failure and trips at once on it.
func (b *breaker) sessionEnded(project, runDir string) {
	if sig := authFailure(runDir); sig != "" {
		b.trip(fmt.Sprintf("模型鉴权失败（%s，项目 %s）", sig, project))
	}
}

// reset closes the breaker (`foreman resume-all`). It reports whether it was
// tripped.
func (b *breaker) reset(ctx context.Context) (bool, error) {
	b.mu.Lock()
	was := b.rec != nil
	b.rec = nil
	b.env = map[string]time.Time{}
	b.mu.Unlock()
	return was, b.forget(ctx)
}

// authWatch is a sched.SessionStage that tells the breaker when one of its
// sessions ended with a model-authentication failure.
type authWatch struct {
	sched.SessionStage
	project string
	b       *breaker
}

func (w authWatch) Collect(ctx context.Context, job sched.SessionJob, exited sched.Proc, timedOut bool) (model.Event, error) {
	ev, err := w.SessionStage.Collect(ctx, job, exited, timedOut)
	if err == nil {
		w.b.sessionEnded(w.project, job.RunDir)
	}
	return ev, err
}
