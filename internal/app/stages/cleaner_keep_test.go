package stages

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/workspace/git"
)

// test:cleaner-keeps-bundle-branch (D-593 6): before the session repository of a
// dropped bundle is removed, its requirement branch is pushed into the
// project's local keep repository as dropped/<req_id>; never anywhere else. A
// session repository that has no such branch has nothing to keep, and a path
// outside the sessions directory is refused.
func TestCleanerKeepsBundleBranch(t *testing.T) {
	ctx := context.Background()
	r, err := git.New(git.Config{Home: filepath.Join(t.TempDir(), "home"),
		Clock: clock.NewFake(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)),
		Ident: &git.Identity{Name: "seed", Email: "seed@users.noreply.example"}})
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	sessions := filepath.Join(home, "projects", "p", "sessions")
	repo := filepath.Join(sessions, "R-p-1")
	run := func(dir string, args ...string) string {
		t.Helper()
		out, err := r.Run(ctx, dir, args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	run(repo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("part one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(repo, "add", ".")
	run(repo, "commit", "-m", "part one")
	run(repo, "checkout", "-b", "foreman/R-p-1")
	head := run(repo, "rev-parse", "HEAD")

	keep := filepath.Join(home, "projects", "p", "dropped.git")
	c := Cleaner{SessionsDir: sessions, Git: r, KeepDir: keep}
	if err := c.KeepBranch(ctx, repo, "foreman/R-p-1", "R-p-1"); err != nil {
		t.Fatal(err)
	}
	if got := run(keep, "rev-parse", "refs/heads/dropped/R-p-1"); got != head {
		t.Errorf("kept branch at %q, want the session branch head %q", got, head)
	}
	if err := c.KeepBranch(ctx, repo, "foreman/R-p-1", "R-p-1"); err != nil {
		t.Errorf("keeping twice: %v", err)
	}
	// No such branch in the session repo: nothing to keep, nothing to fail on.
	if err := c.KeepBranch(ctx, repo, "foreman/R-p-9", "R-p-9"); err != nil {
		t.Errorf("a session without the branch: %v", err)
	}
	if err := c.KeepBranch(ctx, filepath.Join(home, "elsewhere"), "foreman/R-p-1", "R-p-1"); err == nil {
		t.Error("a repository outside the sessions directory must be refused")
	}
	if err := (Cleaner{SessionsDir: sessions}).KeepBranch(ctx, repo, "foreman/R-p-1", "R-p-1"); err == nil {
		t.Error("a Cleaner with no keep repository must fail, so the session repo stays")
	}
}
