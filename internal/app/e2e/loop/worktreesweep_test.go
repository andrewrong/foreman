package loop

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/ops"
	"github.com/andrewrong/foreman/internal/testkit"
)

// sweepRepo is a real repository with agent worktrees under .claude/worktrees.
type sweepRepo struct {
	t    *testing.T
	root string
	clk  clock.Clock
}

func newSweepRepo(t *testing.T, clk clock.Clock) *sweepRepo {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &sweepRepo{t: t, root: root, clk: clk}
	r.git("init", "-q", "-b", "main")
	testkit.WriteFileMode(t, filepath.Join(root, "a.txt"), "x\n", 0o644)
	r.git("add", ".")
	r.git("commit", "-q", "-m", "init")
	return r
}

func (r *sweepRepo) git(args ...string) {
	r.t.Helper()
	if _, err := ops.Git(context.Background(), r.root, nil, append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...); err != nil {
		r.t.Fatal(err)
	}
}

// add makes a worktree whose files were last touched age ago (by the fake clock).
func (r *sweepRepo) add(name string, age time.Duration) string {
	r.t.Helper()
	p := filepath.Join(r.root, ".claude", "worktrees", name)
	r.git("worktree", "add", "-q", "-b", "br-"+name, p)
	at := r.clk.Now().Add(-age)
	err := filepath.WalkDir(p, func(f string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(f, at, at)
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return p
}

func present(p string) bool { _, err := os.Stat(p); return err == nil }

// test:worktree-sweep-daemon-tick (D-450): foremand sweeps the configured repo
// on its interval: the idle worktree goes, the locked and the active ones stay,
// the log names what was removed, and a tick that removes nothing says nothing.
func TestWorktreeSweepDaemonTick(t *testing.T) {
	t.Parallel()
	w := QuietBaseWorld(t, nil)
	repo := newSweepRepo(t, w.Clk)
	stale := repo.add("stale", 48*time.Hour)
	locked := repo.add("locked", 48*time.Hour)
	repo.git("worktree", "lock", locked)
	active := repo.add("active", time.Hour)
	w.Cfg.WorktreeSweep = schema.WorktreeSweep{Repos: []string{repo.root}, Interval: schema.Duration(time.Hour), Idle: schema.Duration(6 * time.Hour)}

	sv := Serve(t, w.App, w.Cfg, w.Clk, 30*time.Minute, nil)
	<-sv.Ticks
	if present(stale) || !present(locked) || !present(active) {
		t.Fatalf("after the first tick: stale=%v locked=%v active=%v, want false true true\n%s", present(stale), present(locked), present(active), sv.Out.String())
	}
	if !strings.Contains(sv.Out.String(), "removed "+stale) {
		t.Errorf("log lacks the removed line:\n%s", sv.Out.String())
	}

	late := repo.add("late", 48*time.Hour)
	sv.Step(30 * time.Minute) // inside the interval
	if !present(late) {
		t.Fatal("swept again before the interval was up")
	}
	sv.Step(30 * time.Minute)
	if present(late) {
		t.Fatalf("idle worktree survived the next interval\n%s", sv.Out.String())
	}
	if !present(active) || !strings.Contains(sv.Out.String(), "removed "+late) {
		t.Errorf("active worktree removed or log missing: %s", sv.Out.String())
	}
	before := sv.Out.String()
	sv.Step(time.Hour)
	if sv.Out.String() != before {
		t.Errorf("a sweep that removed nothing wrote to the log: %q", strings.TrimPrefix(sv.Out.String(), before))
	}

	// D-734: a dirty worktree idle for less than 72 hours stays, and each sweep
	// says so in one line.
	paused := repo.add("paused", 48*time.Hour)
	testkit.WriteFileMode(t, filepath.Join(paused, "wip.txt"), "unfinished\n", 0o644)
	at := w.Clk.Now().Add(-48 * time.Hour)
	for _, p := range []string{filepath.Join(paused, "wip.txt"), paused} {
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	sv.Step(time.Hour)
	if added := strings.TrimPrefix(sv.Out.String(), before); !present(paused) || strings.Count(added, "keep "+paused+" (dirty, modified within 72h0m0s)") != 1 {
		t.Errorf("paused worktree: present=%v, logged %q", present(paused), added)
	}
}

// test:worktree-sweep-daemon-off (D-450): with no repos configured the daemon
// sweeps nothing.
func TestWorktreeSweepDaemonOff(t *testing.T) {
	t.Parallel()
	w := QuietBaseWorld(t, func(cfg *app.Config) {
		cfg.WorktreeSweep = schema.WorktreeSweep{Interval: schema.Duration(time.Hour), Idle: schema.Duration(time.Hour)}
	})
	repo := newSweepRepo(t, w.Clk)
	stale := repo.add("stale", 48*time.Hour)
	sv := Serve(t, w.App, w.Cfg, w.Clk, time.Hour, nil)
	<-sv.Ticks
	sv.Step(time.Hour)
	if !present(stale) {
		t.Fatalf("a worktree was swept without configured repos\n%s", sv.Out.String())
	}
}
