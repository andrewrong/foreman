package stages

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// syncEnv is a project whose requirement r1 has a branch and a session repo that
// were cut from main, with main moving on afterwards (the way a prerequisite of
// the requirement merges while it is held).
type syncEnv struct {
	t      *testing.T
	ctx    context.Context
	r      *git.Runner
	work   string
	remote string
	w      Workspace
	dir    string // the session repo
}

const syncBranch = "foreman/r1"

func (e *syncEnv) git(dir string, args ...string) {
	e.t.Helper()
	if _, err := e.r.Run(e.ctx, dir, args...); err != nil {
		e.t.Fatal(err)
	}
}

// commit writes file (content = body) in the work clone on branch and pushes it.
func (e *syncEnv) commit(branch, file, body string) {
	e.t.Helper()
	e.git(e.work, "checkout", "-B", branch, "origin/"+branch)
	if err := os.WriteFile(filepath.Join(e.work, file), []byte(body), 0o600); err != nil {
		e.t.Fatal(err)
	}
	e.git(e.work, "add", "-A")
	e.git(e.work, "commit", "-m", file)
	e.git(e.work, "push", "origin", "HEAD:refs/heads/"+branch)
	e.git(e.work, "fetch", "origin")
}

func newSyncEnv(t *testing.T) *syncEnv {
	t.Helper()
	ctx := context.Background()
	r, err := git.New(git.Config{Home: filepath.Join(t.TempDir(), "home"),
		Clock: clock.NewFake(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)),
		Ident: &git.Identity{Name: "seed", Email: "seed@users.noreply.example"}})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	e := &syncEnv{t: t, ctx: ctx, r: r, remote: filepath.Join(root, "remote.git"), work: filepath.Join(root, "work")}
	e.git("", "init", "--bare", "-b", "main", e.remote)
	if err := os.MkdirAll(e.work, 0o700); err != nil {
		t.Fatal(err)
	}
	e.git(e.work, "init", "-b", "main")
	e.git(e.work, "remote", "add", "origin", e.remote)
	if err := os.WriteFile(filepath.Join(e.work, "seed.txt"), []byte("seed"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.git(e.work, "add", "-A")
	e.git(e.work, "commit", "-m", "seed")
	e.git(e.work, "push", "origin", "HEAD:refs/heads/main")
	e.git(e.work, "push", "origin", "HEAD:refs/heads/"+syncBranch)
	e.git(e.work, "fetch", "origin")
	m, err := session.CloneMirror(ctx, r, session.MirrorDir(r.Home(), "p"), e.remote)
	if err != nil {
		t.Fatal(err)
	}
	integ, err := integrate.Init(ctx, r, m, filepath.Join(t.TempDir(), "integ"), git.Identity{Name: "foreman", Email: "foreman@users.noreply.example"})
	if err != nil {
		t.Fatal(err)
	}
	ident := git.Identity{Name: "foreman-session", Email: "foreman-session@users.noreply.example"}
	e.w = Workspace{Git: r, Mirror: m, Integ: integ, Ident: ident}
	e.dir = filepath.Join(t.TempDir(), "sess")
	e.cutSession()
	return e
}

// cutSession (re)creates the session repo from the requirement branch as the
// mirror has it.
func (e *syncEnv) cutSession() {
	e.t.Helper()
	if err := e.w.Mirror.Update(e.ctx); err != nil {
		e.t.Fatal(err)
	}
	if err := e.w.Integ.SyncFromMirror(e.ctx); err != nil {
		e.t.Fatal(err)
	}
	if err := os.RemoveAll(e.dir); err != nil {
		e.t.Fatal(err)
	}
	if _, err := session.Create(e.ctx, e.r, e.w.Mirror, e.dir, session.Spec{ReqID: "r1", BaseBranch: syncBranch, Identity: e.w.Ident}); err != nil {
		e.t.Fatal(err)
	}
}

// test:workspace-sync-base-brings-main-into-session-repo (D-413): a prerequisite
// merged to main after the session repo was cut; the retried coder round starts
// in a session repo that holds it.
func TestWorkspaceSyncBaseBringsMainIntoSessionRepo(t *testing.T) {
	e := newSyncEnv(t)
	e.commit("main", "prereq.txt", "added by the prerequisite")
	if err := e.w.SyncBase(e.ctx, "r1", e.dir, syncBranch); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(e.dir, "prereq.txt")); err != nil || string(b) != "added by the prerequisite" {
		t.Fatalf("the session repo does not hold what main gained (%q, %v)", b, err)
	}
	head, _ := e.r.Line(e.ctx, e.dir, "rev-parse", "HEAD")
	tip, err := e.w.Integ.BranchSHA(e.ctx, "r1")
	if err != nil || head != tip {
		t.Errorf("session HEAD %q, requirement branch %q (%v): want the same merge commit", head, tip, err)
	}
	// Up to date: the session repo (and its working tree) is left alone.
	if err := os.WriteFile(filepath.Join(e.dir, "wip.txt"), []byte("wip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.w.SyncBase(e.ctx, "r1", e.dir, syncBranch); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "wip.txt")); err != nil {
		t.Errorf("a session repo that already holds main was replaced: %v", err)
	}
}

// test:workspace-sync-base-keeps-unmerged-session-commits (D-413): commits of the
// session that are not merged back yet are not thrown away; the base merge before
// the check (D-154) carries main in.
func TestWorkspaceSyncBaseKeepsUnmergedSessionCommits(t *testing.T) {
	e := newSyncEnv(t)
	if err := os.WriteFile(filepath.Join(e.dir, "mine.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	gd := filepath.Join(e.dir, ".git")
	e.git("", "--git-dir", gd, "--work-tree", e.dir, "add", "-A")
	e.git("", "--git-dir", gd, "--work-tree", e.dir, "commit", "-m", "mine")
	e.commit("main", "prereq.txt", "x")
	if err := e.w.SyncBase(e.ctx, "r1", e.dir, syncBranch); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "mine.txt")); err != nil {
		t.Errorf("unmerged session work was dropped: %v", err)
	}
}

// test:workspace-sync-base-reports-conflict (D-413): a real conflict is returned
// as one, and the session repo gets the default branch as refs/foreman/default
// for the coder to merge.
func TestWorkspaceSyncBaseReportsConflict(t *testing.T) {
	e := newSyncEnv(t)
	e.commit(syncBranch, "seed.txt", "branch side")
	e.commit("main", "seed.txt", "main side")
	e.cutSession()
	err := e.w.SyncBase(e.ctx, "r1", e.dir, syncBranch)
	var ce *integrate.ConflictError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want a *ConflictError", err)
	}
	if _, err := e.r.Line(e.ctx, "", "--git-dir", filepath.Join(e.dir, ".git"), "rev-parse", "--verify", integrate.DefaultRef); err != nil {
		t.Errorf("the default branch is not in the session repo for the coder to merge: %v", err)
	}
}

// test:workspace-session-base-branch-local (D-538): the re-cloned session repo
// has a local branch of the project's base name at the fork point, so
// `git diff --quiet main -- <file>` shows only the requirement's own changes:
// a file main gained passes, a file the requirement touched fails.
func TestWorkspaceSessionBaseBranchLocal(t *testing.T) {
	e := newSyncEnv(t)
	e.commit(syncBranch, "mine.txt", "the requirement's own change")
	e.cutSession()
	e.commit("main", "prereq.txt", "added by the prerequisite")
	if err := e.w.SyncBase(e.ctx, "r1", e.dir, syncBranch); err != nil {
		t.Fatal(err)
	}
	diff := func(file string) error {
		_, err := e.r.Run(e.ctx, e.dir, "diff", "--quiet", "main", "--", file)
		return err
	}
	if err := diff("prereq.txt"); err != nil {
		t.Errorf("diff against main over a file only main changed: %v", err)
	}
	if err := diff("mine.txt"); err == nil {
		t.Error("diff against main over a file the requirement touched passed")
	}
}
