package failure

import (
	"context"
	"database/sql"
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
	// ClassBreaker is the class of the issue-log entry of a trip.
	ClassBreaker = "breaker"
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

// Breaker is the global circuit breaker.
type Breaker struct {
	db     *sqlite.DB // global.db
	clock  clock.Clock
	issues *IssueLog
	// version and config identify this daemon start. config covers the
	// per-project settings, never a token: fixing a token alone needs resume-all.
	version, config string
	Logf            func(format string, args ...any)

	mu  sync.Mutex
	rec *tripRecord
	// pauseUntil and pauseReason are a timed pause of all dispatch (the model
	// usage limit, D-173): not persisted, lifted by the clock or by Reset.
	pauseUntil  time.Time
	pauseReason string
	env         map[string]time.Time // project -> its latest environment-class failure
}

// NewBreaker returns a closed breaker; config identifies the daemon start (see Breaker).
func NewBreaker(db *sqlite.DB, clk clock.Clock, issues *IssueLog, version, config string) *Breaker {
	return &Breaker{db: db, clock: clk, issues: issues, version: version, config: config, env: map[string]time.Time{}}
}

// Load reads a persisted trip. A trip made under another version or
// configuration is cleared: whatever caused it may be fixed. It reports
// whether it cleared one.
func (b *Breaker) Load(ctx context.Context) (cleared bool, err error) {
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
		return true, b.Forget(ctx)
	}
	b.mu.Lock()
	b.rec = &rec
	b.mu.Unlock()
	return false, nil
}

func (b *Breaker) Forget(ctx context.Context) error {
	return b.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM meta WHERE key = ?`, breakerKey)
		return err
	})
}

// Halted is sched.Deps.Halted: true while tripped.
func (b *Breaker) Halted() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.rec != nil || b.clock.Now().Before(b.pauseUntil)
}

// Pause holds all dispatch until the given time (D-173) and reports whether it
// started a pause rather than extended or kept one. A tripped breaker is not
// touched. Nothing is persisted: a restarted daemon that dispatches into the
// same limit pauses again.
func (b *Breaker) Pause(until time.Time, reason string) (started bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	started = !b.clock.Now().Before(b.pauseUntil)
	if until.After(b.pauseUntil) {
		b.pauseUntil, b.pauseReason = until, reason
	}
	return started
}

// PausedUntil is when the running usage-limit pause ends (D-173); the zero
// time when none runs. A trip is not a pause and reports nothing here.
func (b *Breaker) PausedUntil() time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.clock.Now().Before(b.pauseUntil) {
		return b.pauseUntil
	}
	return time.Time{}
}

// Reason is the Chinese cause for `foreman status`; "" when not tripped.
func (b *Breaker) Reason() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.rec == nil {
		if b.clock.Now().Before(b.pauseUntil) {
			return b.pauseReason
		}
		return ""
	}
	return b.rec.Reason
}

// Trip opens the breaker once: persisted, and one entry in the issue log.
// Nothing is sent to the owner.
func (b *Breaker) Trip(reason string) {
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
	if err != nil && b.Logf != nil {
		b.Logf("breaker: persist trip: %v", err)
	}
	if b.issues != nil {
		_ = b.issues.Add(IssueEntry{Project: "*", Where: "breaker", Class: ClassBreaker, Head: rec.At, Reason: reason})
	}
}

// EnvFailure notes an environment-class failure (D-105) of project, and trips
// when two distinct projects have one within breakerEnvWindow.
func (b *Breaker) EnvFailure(project string) {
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
		b.Trip(fmt.Sprintf("%d 分钟内项目 %s 都出现环境类失败", int(breakerEnvWindow/time.Minute), strings.Join(hit, "、")))
	}
}

// SessionEnded looks at a session that has ended for a model-authentication
// failure and trips at once on it.
func (b *Breaker) SessionEnded(project, runDir string) {
	if sig := authFailure(runDir); sig != "" {
		b.Trip(fmt.Sprintf("模型鉴权失败（%s，项目 %s）", sig, project))
	}
}

// Reset closes the breaker (`foreman resume-all`). It reports whether it was
// tripped.
func (b *Breaker) Reset(ctx context.Context) (bool, error) {
	b.mu.Lock()
	was := b.rec != nil
	b.rec = nil
	was = was || b.clock.Now().Before(b.pauseUntil)
	b.pauseUntil = time.Time{}
	b.env = map[string]time.Time{}
	b.mu.Unlock()
	return was, b.Forget(ctx)
}

// AuthWatch is a sched.SessionStage that tells the breaker when one of its
// sessions ended with a model-authentication failure.
type AuthWatch struct {
	sched.SessionStage
	Project string
	B       *Breaker
}

func (w AuthWatch) Collect(ctx context.Context, job sched.SessionJob, exited sched.Proc, timedOut bool) (model.Event, error) {
	ev, err := w.SessionStage.Collect(ctx, job, exited, timedOut)
	if err == nil {
		w.B.SessionEnded(w.Project, job.RunDir)
	}
	return ev, err
}
