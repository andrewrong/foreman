package stages

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// test:req-after-start-from-latest-main (D-188): a requirement that waited for a
// prerequisite starts from a main that already holds the prerequisite's merge,
// because CreateSessionRepo updates the mirror before it clones from it.
func TestReqAfterStartFromLatestMain(t *testing.T) {
	ctx := context.Background()
	r, err := git.New(git.Config{Home: filepath.Join(t.TempDir(), "home"),
		Clock: clock.NewFake(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)),
		Ident: &git.Identity{Name: "seed", Email: "seed@users.noreply.example"}})
	if err != nil {
		t.Fatal(err)
	}
	run := func(dir string, args ...string) {
		t.Helper()
		if _, err := r.Run(ctx, dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	remote, work := filepath.Join(root, "remote.git"), filepath.Join(root, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	run("", "init", "--bare", "-b", "main", remote)
	run(work, "init", "-b", "main")
	commit := func(file string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(work, file), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
		run(work, "add", "-A")
		run(work, "commit", "-m", file)
		run(work, "push", remote, "HEAD:refs/heads/main")
	}
	commit("seed.txt")
	m, err := session.CloneMirror(ctx, r, session.MirrorDir(r.Home(), "p"), remote)
	if err != nil {
		t.Fatal(err)
	}
	integ, err := integrate.Init(ctx, r, m, filepath.Join(t.TempDir(), "integ"), git.Identity{Name: "foreman", Email: "foreman@users.noreply.example"})
	if err != nil {
		t.Fatal(err)
	}
	w := Workspace{Git: r, Mirror: m, Integ: integ,
		Ident: git.Identity{Name: "foreman-session", Email: "foreman-session@users.noreply.example"}}

	commit("prerequisite-merged.txt") // the prerequisite merges after the mirror was cloned
	dir := filepath.Join(t.TempDir(), "sess")
	if _, err := w.CreateSessionRepo(ctx, "R-p-2", dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "prerequisite-merged.txt")); err != nil {
		t.Fatalf("the session repo does not start from the latest main: %v", err)
	}
	// The integration directory sees the same main the session started from, or the
	// plan gate's diff against it would list the owner's newer commits as the author's.
	want, err := r.Line(ctx, work, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.Line(ctx, integ.Path, "rev-parse", "refs/remotes/mirror/main"); err != nil || got != want {
		t.Fatalf("integration dir sees main %q (%v), want %q", got, err, want)
	}
}
