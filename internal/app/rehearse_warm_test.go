package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// newMirrorAt returns a mirror of a remote whose main has one commit.
func newMirrorAt(t *testing.T) *session.Mirror {
	t.Helper()
	ctx, root := context.Background(), t.TempDir()
	clk := clock.NewFake(time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC))
	g, err := wsgit.New(wsgit.Config{Home: filepath.Join(root, "home"), Clock: clk,
		Ident: &wsgit.Identity{Name: "seed", Email: "seed@users.noreply.example"}})
	if err != nil {
		t.Fatal(err)
	}
	remote, work := filepath.Join(root, "remote.git"), filepath.Join(root, "work")
	for _, c := range [][]string{{"", "init", "--bare", "-b", "main", remote}, {"", "init", "-b", "main", work},
		{work, "commit", "--allow-empty", "-m", "seed"}, {work, "push", remote, "HEAD:refs/heads/main"}} {
		if _, err := g.Run(ctx, c[0], c[1:]...); err != nil {
			t.Fatal(err)
		}
	}
	m, err := session.CloneMirror(ctx, g, filepath.Join(root, "mirror.git"), remote)
	if err != nil {
		t.Fatal(err)
	}
	m.UseClock(clk)
	return m
}

// D-484: the rehearsal warms the project cache first. A head whose warm-up
// failed before (a tool the toolchain file declares was not installed yet) is
// tried again, and a warm-up that still fails stops the rehearsal with its
// reason instead of letting L0 fail on an empty cache.
func TestRehearsalWarmRetriesFailedHead(t *testing.T) {
	ctx := context.Background()
	m := newMirrorAt(t) // one commit on main
	head, err := m.BranchSHA(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	var fail bool
	p := &Project{ProjectID: "demo", Mirror: m, CacheDir: t.TempDir()}
	p.warmFn = func(_ context.Context, _ Config, sha string) recover.Check {
		calls++
		if sha != head {
			t.Errorf("warmed %s, want %s", sha, head)
		}
		if fail {
			return recover.Check{Name: warmCheck, Detail: "toolchain: node@20 is declared in mise.toml but not installed"}
		}
		return recover.Check{Name: warmCheck, OK: true, Detail: "warmed"}
	}
	p.warmFailed.Store(head) // the daemon's start-up warm-up failed for this head

	if err := p.warmForRehearsal(ctx, Config{}); err != nil || calls != 1 {
		t.Fatalf("failed head must be retried: calls=%d err=%v", calls, err)
	}
	fail = true
	err = p.warmForRehearsal(ctx, Config{})
	if err == nil || !strings.Contains(err.Error(), "node@20 is declared in mise.toml but not installed") {
		t.Fatalf("a warm-up that fails again must stop the rehearsal with its reason, got %v", err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
}
