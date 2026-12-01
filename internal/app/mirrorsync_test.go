package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// The loop's own call (tickMirrors, what Serve runs each round) brings an
// idle project's mirror up to the owner's push after ten minutes, in the
// background, and Wait lets the daemon end with nothing left running.
func TestIdleMirrorRefreshRunsFromTheLoop(t *testing.T) {
	ctx, root := context.Background(), t.TempDir()
	clk := clock.NewFake(time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC))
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
	a := &App{Projects: []*Project{{ProjectID: "demo", Mirror: m}}}
	a.tickMirrors(ctx, clk, t.Logf)
	want := commit("owner push")
	clk.Advance(session.RefreshEvery)
	a.tickMirrors(ctx, clk, t.Logf)
	a.waitMirrors()
	if got, err := m.BranchSHA(ctx, "main"); err != nil || got != want {
		t.Fatalf("idle mirror head = %q (%v), want %s", got, err, want)
	}
}
