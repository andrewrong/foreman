package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// test:tool-versions-daemon-wiring (D-560): the views UseTools returns read the
// daemon's wired projects (target branch) and tracking-only projects (tracked
// branch) from their mirrors, and skip an entry without a mirror.
func TestToolVersionsDaemonWiring(t *testing.T) {
	ctx, root := context.Background(), t.TempDir()
	clk := clock.NewFake(time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC))
	stores, err := sqlite.Open(ctx, filepath.Join(root, "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	g, err := wsgit.New(wsgit.Config{Home: filepath.Join(root, "home"), Clock: clk, Ident: &wsgit.Identity{Name: "seed", Email: "seed@users.noreply.example"}})
	if err != nil {
		t.Fatal(err)
	}
	remote, work := filepath.Join(root, "remote.git"), filepath.Join(root, "work")
	for _, c := range [][]string{{"", "init", "--bare", "-b", "main", remote}, {"", "init", "-b", "main", work}} {
		if _, err := g.Run(ctx, c[0], c[1:]...); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(work, "mise.toml"), []byte("[tools]\ngo = \"1.27.1\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][]string{{"add", "-A"}, {"commit", "-m", "seed"}, {"push", remote, "HEAD:refs/heads/main"}} {
		if _, err := g.Run(ctx, work, c...); err != nil {
			t.Fatal(err)
		}
	}
	m, err := session.CloneMirror(ctx, g, filepath.Join(root, "mirror.git"), remote)
	if err != nil {
		t.Fatal(err)
	}
	a := &App{Stores: stores, Projects: []*Project{{ProjectID: "demo", Mirror: m}, {ProjectID: "nomirror"}},
		Tracked: []*Tracked{{Name: "watched", Branch: "main", Mirror: m}}}
	views := a.UseTools(clk, root, nil, nil)
	if err := views.Store.Set("go", "1.27.1"); err != nil {
		t.Fatal(err)
	}
	tv, err := views.Matrix(ctx)
	if err != nil || len(tv.Projects) != 2 {
		t.Fatalf("projects = %+v, %v; want demo and watched", tv.Projects, err)
	}
	for _, p := range tv.Projects {
		if c := p.Cells[0]; c.Tool != "go" || c.State != "same" {
			t.Errorf("%s: %+v, want go same", p.Project, c)
		}
	}
}

// Task 566 (D-560, task 566): a tracking-only mirror the
// daemon wires and syncs hourly shows no stale note on the tool page until two
// sync periods pass without a fetch.
func TestToolVersionsStaleTrackedWiring(t *testing.T) {
	ctx, root := context.Background(), t.TempDir()
	clk := clock.NewFake(time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC))
	stores, err := sqlite.Open(ctx, filepath.Join(root, "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	g, err := wsgit.New(wsgit.Config{Home: filepath.Join(root, "home"), Clock: clk, Ident: &wsgit.Identity{Name: "seed", Email: "seed@users.noreply.example"}})
	if err != nil {
		t.Fatal(err)
	}
	remote, work := filepath.Join(root, "remote.git"), filepath.Join(root, "work")
	for _, c := range [][]string{{"", "init", "--bare", "-b", "main", remote}, {"", "init", "-b", "main", work}, {work, "commit", "--allow-empty", "-m", "seed"}, {work, "push", remote, "HEAD:refs/heads/main"}} {
		if _, err := g.Run(ctx, c[0], c[1:]...); err != nil {
			t.Fatal(err)
		}
	}
	a := &App{Stores: stores, Git: g}
	if err := a.wireTracked(ctx, Config{Home: filepath.Join(root, "home"), Clock: clk, Tracked: []TrackedConfig{{Name: "watched", Remote: remote, Branch: "main"}}}); err != nil {
		t.Fatal(err)
	}
	views := a.UseTools(clk, root, nil, nil)
	note := func() string {
		tv, err := views.Matrix(ctx)
		if err != nil || len(tv.Projects) != 1 {
			t.Fatalf("projects = %+v, %v", tv.Projects, err)
		}
		return tv.Projects[0].StaleNote
	}
	if note() == "" {
		t.Fatal("not fetched yet: want the note")
	}
	a.SyncTracked(ctx, clk, nil)
	clk.Advance(TrackedSyncEvery)
	if n := note(); n != "" {
		t.Errorf("fetched one sync period ago: note %q, want none", n)
	}
	clk.Advance(TrackedSyncEvery + time.Minute)
	if note() == "" {
		t.Error("no fetch for over two sync periods: want the note")
	}
}
