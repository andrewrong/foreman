// Package toolmise finds new releases of the managed tools (D-536): it asks
// mise for the latest stable version of each, installs a newer one, runs the
// optional post-install hook, and only then moves the version table. Nothing is
// ever uninstalled: running sessions and unfinished projects still use the old
// versions.
package toolmise

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// Tools is the fixed list of tools whose releases are watched; each name is
// also the mise tool name.
func Tools() []string {
	return []string{"go", "node", "python", "pnpm", "rust", "uv", "bun", "golangci-lint", "gitleaks"}
}

// Mise is the part of the mise program the watch uses. There is no uninstall.
type Mise interface {
	Latest(ctx context.Context, tool string) (string, error)
	Install(ctx context.Context, tool, version string) error
	Where(ctx context.Context, tool, version string) (string, error)
}

// Table is the central version table. Get returns "" for a tool with no value.
type Table interface {
	Get(ctx context.Context, tool string) (string, error)
	Set(ctx context.Context, tool, version string) error
}

// Hook runs the post-install argv.
type Hook interface {
	Run(ctx context.Context, argv []string) error
}

// Defaults of Config.
const (
	CheckEvery    = 6 * time.Hour
	lookupTimeout = time.Minute
	installLimit  = 30 * time.Minute
	hookLimit     = 10 * time.Minute
	noteAfter     = 2 // consecutive failures of one tool and version before the note
)

// Config wires a Watcher. Zero timeouts and Every take the defaults; a nil Hook
// or empty PostInstall means no hook; a nil Note means failures are not noted.
type Config struct {
	Clock     clock.Clock
	Mise      Mise
	Table     Table
	Hook      Hook
	StatePath string // survives restarts: last check time and failure runs

	PostInstall []string // tools.post_install (D-536)

	// Note leaves one note for the main window; called once per failure story.
	Note func(ctx context.Context, text string) error

	Every          time.Duration
	LookupTimeout  time.Duration
	InstallTimeout time.Duration
	HookTimeout    time.Duration
}

// Watcher is the release watch.
type Watcher struct {
	c  Config
	mu sync.Mutex
}

// New builds a Watcher.
func New(c Config) *Watcher {
	if c.Every <= 0 {
		c.Every = CheckEvery
	}
	if c.LookupTimeout <= 0 {
		c.LookupTimeout = lookupTimeout
	}
	if c.InstallTimeout <= 0 {
		c.InstallTimeout = installLimit
	}
	if c.HookTimeout <= 0 {
		c.HookTimeout = hookLimit
	}
	return &Watcher{c: c}
}

// Tick runs one check when the last one is at least Every ago (the time is kept
// in StatePath, so a restart does not start another). An install can take
// minutes: call it off the daemon's tick path. A second call while one runs
// returns at once. The error is a cancelled ctx or an unwritable state file;
// failures of single tools are retried at the next check and noted.
func (w *Watcher) Tick(ctx context.Context) error {
	if !w.mu.TryLock() {
		return nil
	}
	defer w.mu.Unlock()
	now := w.c.Clock.Now()
	st := loadState(w.c.StatePath)
	if d := now.Sub(st.CheckedAt); !st.CheckedAt.IsZero() && d >= 0 && d < w.c.Every {
		return nil
	}
	var due []string // tools whose failure run has just reached the note
	for _, tool := range Tools() {
		if err := ctx.Err(); err != nil {
			return err
		}
		version, err := w.upgrade(ctx, tool)
		if err != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if w.record(&st, tool, version, err) {
			due = append(due, tool)
		}
		if err := st.save(w.c.StatePath); err != nil {
			return err
		}
	}
	if len(due) > 0 {
		w.note(ctx, &st, due)
	}
	st.CheckedAt = now
	return st.save(w.c.StatePath)
}

// upgrade brings one tool to the latest stable version when that is newer than
// the table value. It returns the version it worked on ("" before it is known).
func (w *Watcher) upgrade(ctx context.Context, tool string) (string, error) {
	var out string
	err := w.bounded(ctx, w.c.LookupTimeout, func(c context.Context) (err error) {
		out, err = w.c.Mise.Latest(c, tool)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("mise latest: %w", err)
	}
	latest, ok := parseVersion(out)
	if !ok {
		return "", fmt.Errorf("mise latest printed %q, not a plain stable version", tail(out))
	}
	version := strings.TrimSpace(out)
	cur, err := w.c.Table.Get(ctx, tool)
	if err != nil {
		return version, fmt.Errorf("version table: %w", err)
	}
	if cur != "" {
		curV, ok := parseVersion(cur)
		if !ok {
			return version, fmt.Errorf("table value %q is not a plain version", cur)
		}
		if compare(latest, curV) <= 0 {
			return version, nil
		}
	}
	if err := w.bounded(ctx, w.c.InstallTimeout, func(c context.Context) error {
		return w.c.Mise.Install(c, tool, version)
	}); err != nil {
		return version, fmt.Errorf("install %s@%s: %w", tool, version, err)
	}
	if len(w.c.PostInstall) > 0 && w.c.Hook != nil {
		if err := w.postInstall(ctx, tool, version); err != nil {
			return version, err
		}
	}
	if err := w.c.Table.Set(ctx, tool, version); err != nil {
		return version, fmt.Errorf("set version table: %w", err)
	}
	return version, nil
}

func (w *Watcher) postInstall(ctx context.Context, tool, version string) error {
	var dir string
	if err := w.bounded(ctx, w.c.LookupTimeout, func(c context.Context) (err error) {
		dir, err = w.c.Mise.Where(c, tool, version)
		return err
	}); err != nil {
		return fmt.Errorf("mise where %s@%s: %w", tool, version, err)
	}
	argv := append(append([]string(nil), w.c.PostInstall...), tool, version, dir)
	if err := w.bounded(ctx, w.c.HookTimeout, func(c context.Context) error {
		return w.c.Hook.Run(c, argv)
	}); err != nil {
		return fmt.Errorf("post-install hook for %s@%s: %w", tool, version, err)
	}
	return nil
}

// bounded runs f with a context that ends after d on the injected clock.
func (w *Watcher) bounded(ctx context.Context, d time.Duration, f func(context.Context) error) error {
	c, cancel := clock.WithTimeout(ctx, w.c.Clock, d)
	defer cancel()
	err := f(c)
	if err != nil && errors.Is(context.Cause(c), context.DeadlineExceeded) {
		return fmt.Errorf("timed out after %s: %w", d, err)
	}
	return err
}

// record keeps the failure runs: a success clears the tool's, a failure extends
// it (a new version starts a new one). It reports whether the run has just
// reached the note.
func (w *Watcher) record(st *state, tool, version string, err error) bool {
	if err == nil {
		delete(st.Fails, tool)
		return false
	}
	f := st.Fails[tool]
	if f.Version != version || f.Count == 0 {
		f = failure{Version: version}
	}
	f.Count++
	f.Err = err.Error()
	st.Fails[tool] = f
	return f.Count >= noteAfter && !f.Noted && w.c.Note != nil
}

// note leaves one note for the main window for all the tools that reached it in
// this check (a broken mise fails every tool; that is one note, not nine). The
// runs are marked noted only when the note went out, so it is retried otherwise.
func (w *Watcher) note(ctx context.Context, st *state, tools []string) {
	lines := make([]string, len(tools))
	for i, tool := range tools {
		f := st.Fails[tool]
		what := "最新版本查询"
		if f.Version != "" {
			what = "升级到 " + f.Version
		}
		cur, _ := w.c.Table.Get(ctx, tool)
		lines[i] = fmt.Sprintf("%s %s连续失败 %d 次（版本表仍为 %q）：%s", tool, what, f.Count, cur, f.Err)
	}
	text := "工具升级失败（已安装的旧版本不受影响，每 " + w.c.Every.String() + " 重试）：\n" + strings.Join(lines, "\n")
	if w.c.Note(ctx, text) != nil {
		return
	}
	for _, tool := range tools {
		f := st.Fails[tool]
		f.Noted = true
		st.Fails[tool] = f
	}
}
