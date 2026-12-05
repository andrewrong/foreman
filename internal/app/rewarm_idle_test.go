package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// D-315: an idle daemon whose mirror moved to a new default-branch head warms
// the cache for it (no progressed tick needed), so the health check, which
// waits for the warm-up of the head, becomes due; a head already failed is not
// warmed again.
func TestRewarmWhenMirrorHeadMovesWhileIdle(t *testing.T) {
	ctx, root := context.Background(), t.TempDir()
	clk := clock.NewFake(time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC))
	g, err := wsgit.New(wsgit.Config{Home: filepath.Join(root, "home"), Clock: clk,
		Ident: &wsgit.Identity{Name: "seed", Email: "seed@users.noreply.example"}})
	if err != nil {
		t.Fatal(err)
	}
	remote, work := filepath.Join(root, "remote.git"), filepath.Join(root, "work")
	commit := func(msg string) string {
		for _, args := range [][]string{{"commit", "--allow-empty", "-m", msg}, {"push", remote, "HEAD:refs/heads/main"}} {
			if _, err := g.Run(ctx, work, args...); err != nil {
				t.Fatal(err)
			}
		}
		sha, _ := g.Line(ctx, work, "rev-parse", "HEAD")
		return sha
	}
	for _, c := range [][]string{{"", "init", "--bare", "-b", "main", remote}, {"", "init", "-b", "main", work}} {
		if _, err := g.Run(ctx, c[0], c[1:]...); err != nil {
			t.Fatal(err)
		}
	}
	commit("seed")
	m, err := session.CloneMirror(ctx, g, filepath.Join(root, "mirror.git"), remote)
	if err != nil {
		t.Fatal(err)
	}
	m.UseClock(clk)
	var warmed []string
	p := &Project{ProjectID: "demo", Mirror: m, CacheDir: t.TempDir()}
	p.warmFn = func(_ context.Context, _ Config, sha string) recover.Check {
		warmed = append(warmed, sha)
		return recover.Check{Name: warmCheck, Detail: "fake failure"} // a failed warm-up still ends the wait (D-088)
	}
	a := &App{Project: p, Projects: []*Project{p}}
	cfg := Config{}

	head, ready, err := p.readyHead(ctx)
	if err != nil || ready {
		t.Fatalf("before the warm-up: head %s ready=%v err=%v", head, ready, err)
	}
	a.rewarmIdle(ctx, cfg) // head A
	if len(warmed) != 1 || warmed[0] != head {
		t.Fatalf("warmed = %v, want [%s]", warmed, head)
	}

	b := commit("owner push") // the background refresh moves the mirror to B; nothing progressed
	if err := m.Update(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ready, _ := p.readyHead(ctx); ready {
		t.Fatal("head B ready before it was warmed")
	}
	a.rewarmIdle(ctx, cfg)
	if len(warmed) != 2 || warmed[1] != b {
		t.Fatalf("warmed = %v, want B %s second", warmed, b)
	}
	if got, ready, _ := p.readyHead(ctx); got != b || !ready {
		t.Fatalf("after idle re-warm: head %s ready=%v, want %s ready", got, ready, b)
	}
	a.rewarmIdle(ctx, cfg) // nothing moved, B already failed: no repeat
	if len(warmed) != 2 {
		t.Fatalf("warmed again for the same head: %v", warmed)
	}
}
