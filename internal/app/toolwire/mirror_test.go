package toolwire

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// test:toolwire-read-mise (D-537): the planner reads mise.toml from the
// project's mirror at the base branch head: the file's content when the branch
// has one, ok=false when it has none (not an error), and a later commit on the
// remote is seen after the mirror updates.
func TestToolwireReadMise(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	g, err := wsgit.New(wsgit.Config{Home: filepath.Join(root, "home"), Clock: clock.NewFake(time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)),
		Ident: &wsgit.Identity{Name: "seed", Email: "seed@users.noreply.example"}})
	if err != nil {
		t.Fatal(err)
	}
	remote, work := filepath.Join(root, "remote.git"), filepath.Join(root, "work")
	run := func(dir string, args ...string) {
		t.Helper()
		if _, err := g.Run(ctx, dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	run("", "init", "--bare", "-b", "main", remote)
	run(work, "init", "-b", "main")
	commit := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(work, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		run(work, "add", "-A")
		run(work, "commit", "-m", "c "+name)
		run(work, "push", remote, "HEAD:refs/heads/main")
	}
	commit("a.txt", "a\n")
	m, err := session.CloneMirror(ctx, g, filepath.Join(root, "repo.git"), remote)
	if err != nil {
		t.Fatal(err)
	}
	if body, ok, err := ReadMise(ctx, m); err != nil || ok || body != nil {
		t.Fatalf("no mise.toml: %q %v %v", body, ok, err)
	}
	commit("mise.toml", "[tools]\ngo = \"1.27.2\"\n")
	if err := m.Update(ctx); err != nil {
		t.Fatal(err)
	}
	body, ok, err := ReadMise(ctx, m)
	if err != nil || !ok || string(body) != "[tools]\ngo = \"1.27.2\"\n" {
		t.Fatalf("with mise.toml: %q %v %v", body, ok, err)
	}
}
