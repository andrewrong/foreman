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

// test:workspace-adopt-remote-refreshes-session-repo (D-333): after GitHub's
// update-branch the requirement branch on the remote is ahead of foreman's
// copy; AdoptRemote moves the integration branch to it and re-clones the coder's
// session repo from it, so the round starts from the remote tip.
func TestWorkspaceAdoptRemoteRefreshesSessionRepo(t *testing.T) {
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
	commit := func(file, ref string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(work, file), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
		run(work, "add", "-A")
		run(work, "commit", "-m", file)
		run(work, "push", remote, "HEAD:refs/heads/"+ref)
	}
	commit("seed.txt", "main")
	m, err := session.CloneMirror(ctx, r, session.MirrorDir(r.Home(), "p"), remote)
	if err != nil {
		t.Fatal(err)
	}
	integ, err := integrate.Init(ctx, r, m, filepath.Join(t.TempDir(), "integ"), git.Identity{Name: "foreman", Email: "foreman@users.noreply.example"})
	if err != nil {
		t.Fatal(err)
	}
	ident := git.Identity{Name: "foreman-session", Email: "foreman-session@users.noreply.example"}
	w := Workspace{Git: r, Mirror: m, Integ: integ, Ident: ident}

	// foreman's copy of the branch is at main; the session repo was cloned from it.
	const branch = "foreman/r1"
	tip, err := r.Line(ctx, work, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	run(integ.Path, "branch", branch, tip)
	if err := m.ImportBranch(ctx, integ.Path, branch); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "sess")
	if _, err := session.Create(ctx, r, m, dir, session.Spec{ReqID: "r1", BaseBranch: branch, Identity: ident}); err != nil {
		t.Fatal(err)
	}
	// GitHub's copy moves on.
	run(work, "checkout", "-b", branch)
	commit("from-github.txt", branch)

	if err := w.AdoptRemote(ctx, "r1", dir, branch); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "from-github.txt")); err != nil {
		t.Fatalf("the session repo does not start from the remote tip: %v", err)
	}
	want, _ := r.Line(ctx, work, "rev-parse", "HEAD")
	if got, err := integ.BranchSHA(ctx, "r1"); err != nil || got != want {
		t.Errorf("integration branch at %q (%v), want %q", got, err, want)
	}
	if got, err := r.Line(ctx, dir, "rev-parse", "HEAD"); err != nil || got != want {
		t.Errorf("session repo HEAD %q (%v), want %q", got, err, want)
	}
	// Nothing new on the remote: the session repo is left as it is (its working
	// tree may hold the coder's unmerged work).
	if err := os.WriteFile(filepath.Join(dir, "wip.txt"), []byte("wip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := w.AdoptRemote(ctx, "r1", dir, branch); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "wip.txt")); err != nil {
		t.Errorf("a session repo that is up to date was replaced: %v", err)
	}
}
