// Package toolmise finds new releases of the managed tools (D-536, D-559): it
// asks mise for the latest stable version of each and records a newer one as
// available. It installs only for a tool that has no locked version yet (a
// fresh machine): install, the optional post-install hook, then the version
// table. It never moves a locked version and never uninstalls anything.
package toolmise

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/toolver"
)

// Mise is the part of the mise program the watch uses. There is no uninstall.
type Mise interface {
	Latest(ctx context.Context, tool string) (string, error)
	Install(ctx context.Context, tool, version string) error
	Where(ctx context.Context, tool, version string) (string, error)
}

// Hook runs the post-install argv.
type Hook interface {
	Run(ctx context.Context, argv []string) error
}

// The fixed periods and limits of the watch (D-536).
const (
	checkEvery    = 6 * time.Hour
	lookupTimeout = time.Minute
	installLimit  = 30 * time.Minute
	hookLimit     = 10 * time.Minute
	noteAfter     = 2 // consecutive failures of one tool and version before the note
)

// Config wires a Watcher. A nil Hook or empty PostInstall means no hook; a nil Note means failures are not noted.
type Config struct {
	Clock     clock.Clock
	Mise      Mise
	Table     *toolver.Store // the central version table
	Hook      Hook
	StatePath string // survives restarts: last check time and failure runs

	PostInstall []string // tools.post_install (D-536)

	// Note leaves one note for the main window; called once per failure story.
	Note func(ctx context.Context, text string) error
}

// Watcher is the release watch.
type Watcher struct {
	c  Config
	mu sync.Mutex
}

// New builds a Watcher.
func New(c Config) *Watcher {
	return &Watcher{c: c}
}

// Tick runs one check when the last one is at least checkEvery ago (the time is kept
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
	if d := now.Sub(st.CheckedAt); !st.CheckedAt.IsZero() && d >= 0 && d < checkEvery {
		return nil
	}
	var due []string // tools whose failure run has just reached the note
	for _, tool := range toolver.Tools() {
		if err := ctx.Err(); err != nil {
			return err
		}
		version, err := w.check(ctx, tool)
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

// check looks at one tool (D-559). A tool with no locked version gets the latest
// release installed, the hook run and that release locked, so a fresh machine
// works. For a locked tool a newer release is only recorded as available: it is
// not installed and the locked version does not move; an owner's request does
// that. It returns the version it worked on ("" before it is known).
func (w *Watcher) check(ctx context.Context, tool string) (string, error) {
	var out string
	err := w.bounded(ctx, lookupTimeout, func(c context.Context) (err error) {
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
	cur, err := w.c.Table.Get(tool)
	if err != nil {
		return version, fmt.Errorf("version table: %w", err)
	}
	if cur == "" {
		return version, w.lock(ctx, tool, version)
	}
	curV, ok := parseVersion(cur)
	if !ok {
		return version, fmt.Errorf("table value %q is not a plain version", cur)
	}
	if compare(latest, curV) <= 0 {
		if err := w.c.Table.ClearAvailable(tool); err != nil {
			return version, fmt.Errorf("clear available version: %w", err)
		}
		return version, nil
	}
	if err := w.c.Table.NoteAvailable(tool, version); err != nil {
		return version, fmt.Errorf("record available version: %w", err)
	}
	return version, nil
}

// lock installs version, runs the optional hook and only then sets the table.
func (w *Watcher) lock(ctx context.Context, tool, version string) error {
	if err := w.bounded(ctx, installLimit, func(c context.Context) error {
		return w.c.Mise.Install(c, tool, version)
	}); err != nil {
		return fmt.Errorf("install %s@%s: %w", tool, version, err)
	}
	if len(w.c.PostInstall) > 0 && w.c.Hook != nil {
		if err := w.postInstall(ctx, tool, version); err != nil {
			return err
		}
	}
	if err := w.c.Table.Set(tool, version); err != nil {
		return fmt.Errorf("set version table: %w", err)
	}
	return nil
}

func (w *Watcher) postInstall(ctx context.Context, tool, version string) error {
	var dir string
	if err := w.bounded(ctx, lookupTimeout, func(c context.Context) (err error) {
		dir, err = w.c.Mise.Where(c, tool, version)
		return err
	}); err != nil {
		return fmt.Errorf("mise where %s@%s: %w", tool, version, err)
	}
	argv := append(append([]string(nil), w.c.PostInstall...), tool, version, dir)
	if err := w.bounded(ctx, hookLimit, func(c context.Context) error {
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
			what = "安装 " + f.Version
		}
		cur, _ := w.c.Table.Get(tool)
		lines[i] = fmt.Sprintf("%s %s连续失败 %d 次（版本表仍为 %q）：%s", tool, what, f.Count, cur, f.Err)
	}
	text := "工具版本检测失败（已锁定的版本不受影响，每 " + checkEvery.String() + " 重试）：\n" + strings.Join(lines, "\n")
	if w.c.Note(ctx, text) != nil {
		return
	}
	for _, tool := range tools {
		f := st.Fails[tool]
		f.Noted = true
		st.Fails[tool] = f
	}
}
