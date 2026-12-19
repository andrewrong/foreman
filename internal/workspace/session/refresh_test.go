package session

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// A refreshed session repo has the requirement branch's new head checked out,
// and nothing planted in the old repo (a hook, core.hooksPath, core.fsmonitor,
// a filter) runs: git is never executed on the old repo, which is only renamed
// and deleted (D-056).
func TestSessionRefreshDoesNotRunSessionConfig(t *testing.T) {
	ctx := context.Background()
	r := newRunner(t)
	m, err := CloneMirror(ctx, r, MirrorDir(r.Home(), "p"), seedRemote(t, r))
	mustErr(t, err)
	root := t.TempDir()
	dir := filepath.Join(root, "sess")
	_, err = Create(ctx, r, m, dir, Spec{ReqID: "r1", BaseBranch: "main", Identity: sessionIdent()})
	mustErr(t, err)

	// What a hostile session would leave behind: every way git runs a program.
	marker := filepath.Join(root, "executed")
	script := filepath.Join(root, "evil.sh")
	mustErr(t, os.WriteFile(script, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o700))
	hooks := filepath.Join(dir, ".git", "hooks")
	mustErr(t, os.MkdirAll(hooks, 0o700))
	for _, h := range []string{"post-checkout", "reference-transaction", "post-merge", "pre-commit"} {
		mustErr(t, os.WriteFile(filepath.Join(hooks, h), []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o700))
	}
	cfg := filepath.Join(dir, ".git", "config")
	for k, v := range map[string]string{
		"core.hooksPath":            hooks,
		"core.fsmonitor":            script,
		"filter.x.smudge":           script,
		"filter.x.process":          script,
		"core.sshCommand":           script,
		"core.alternateRefsCommand": script,
	} {
		mustErr(t, r.SetConfig(ctx, cfg, k, v))
	}
	mustErr(t, os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("* filter=x\n"), 0o600))
	mustErr(t, os.WriteFile(filepath.Join(dir, "leftover.txt"), []byte("uncommitted\n"), 0o600))

	// The requirement branch moves on in foremand's integration directory.
	integ := filepath.Join(root, "integ")
	must(r.Run(ctx, "", "clone", "--no-checkout", "--", m.Dir, integ))
	must(r.Run(ctx, integ, "checkout", "-q", "-b", "foreman/r1", "origin/main"))
	mustErr(t, os.WriteFile(filepath.Join(integ, "b.txt"), []byte("from step 1\n"), 0o600))
	must(r.Run(ctx, integ, "add", "-A"))
	must(r.Run(ctx, integ, "commit", "-q", "-m", "step 1"))
	tip := must(r.Line(ctx, integ, "rev-parse", "HEAD"))
	mustErr(t, m.ImportBranch(ctx, integ, "foreman/r1"))

	repo, err := Refresh(ctx, r, m, dir, Spec{ReqID: "r1", BaseBranch: "foreman/r1", Identity: sessionIdent()})
	mustErr(t, err)

	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a program planted in the session repo ran during the refresh")
	}
	if repo.Dir != dir || repo.Branch != "foreman/r1" {
		t.Errorf("repo %+v", repo)
	}
	if got := must(r.Line(ctx, "", "--git-dir", filepath.Join(dir, ".git"), "rev-parse", "HEAD")); got != tip {
		t.Errorf("session head %s, want the requirement head %s", got, tip)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "b.txt")); err != nil || string(got) != "from step 1\n" {
		t.Errorf("working tree lacks the merged file: %q %v", got, err)
	}
	for _, gone := range []string{"leftover.txt", ".gitattributes", filepath.Join(".git", "hooks", "post-checkout")} {
		if _, err := os.Stat(filepath.Join(dir, gone)); err == nil {
			t.Errorf("%s of the old session repo survived the refresh", gone)
		}
	}
	for _, sib := range []string{dir + ".new", dir + ".old"} {
		if _, err := os.Stat(sib); err == nil {
			t.Errorf("%s left behind", sib)
		}
	}
	// Idempotent: a repeat (merge-back is re-run after a crash) works.
	if _, err := Refresh(ctx, r, m, dir, Spec{ReqID: "r1", BaseBranch: "foreman/r1", Identity: sessionIdent()}); err != nil {
		t.Fatalf("second refresh: %v", err)
	}
}

// test:session-refresh-base-branch (D-538): a re-cloned session repo has a local base branch at the fork point of
// the requirement branch, so `git diff --quiet <base> -- <file>` in it shows
// only the requirement's own changes, whatever the mirror's base did since.
func TestSessionRefreshBaseBranch(t *testing.T) {
	ctx := context.Background()
	r := newRunner(t)
	remote := seedRemote(t, r)
	m, err := CloneMirror(ctx, r, MirrorDir(r.Home(), "p"), remote)
	mustErr(t, err)
	root := t.TempDir()
	dir := filepath.Join(root, "sess")
	spec := Spec{ReqID: "r1", BaseBranch: "main", DefaultBranch: "main", Identity: sessionIdent()}
	_, err = Create(ctx, r, m, dir, spec)
	mustErr(t, err)
	fork := must(r.Line(ctx, "", "--git-dir", filepath.Join(dir, ".git"), "rev-parse", "main"))

	// The requirement branch gets a step; then the owner moves main on.
	integ := filepath.Join(root, "integ")
	must(r.Run(ctx, "", "clone", "--no-checkout", "--", m.Dir, integ))
	ir := r.WithIdentity(sessionIdent())
	must(ir.Run(ctx, integ, "checkout", "-q", "-b", "foreman/r1", "origin/main"))
	mustErr(t, os.WriteFile(filepath.Join(integ, "b.txt"), []byte("from step 1\n"), 0o600))
	must(ir.Run(ctx, integ, "add", "-A"))
	must(ir.Run(ctx, integ, "commit", "-q", "-m", "step 1"))
	owner := filepath.Join(root, "owner")
	must(r.Run(ctx, "", "clone", "--quiet", remote, owner))
	mustErr(t, os.WriteFile(filepath.Join(owner, "later.txt"), []byte("later\n"), 0o600))
	must(ir.Run(ctx, owner, "add", "-A"))
	must(ir.Run(ctx, owner, "commit", "-q", "-m", "later"))
	must(ir.Run(ctx, owner, "push", "--quiet", "origin", "HEAD:refs/heads/main"))
	mustErr(t, m.Update(ctx))
	mustErr(t, m.ImportBranch(ctx, integ, "foreman/r1"))

	spec.BaseBranch = "foreman/r1"
	_, err = Refresh(ctx, r, m, dir, spec)
	mustErr(t, err)

	if got := must(r.Line(ctx, "", "--git-dir", filepath.Join(dir, ".git"), "rev-parse", "main")); got != fork {
		t.Errorf("main is %s, want the fork point %s", got, fork)
	}
	if _, err := r.Run(ctx, dir, "diff", "--quiet", "main", "--", "later.txt", "a.txt"); err != nil {
		t.Errorf("diff against base over untouched files: %v", err)
	}
	if _, err := r.Run(ctx, dir, "diff", "--quiet", "main", "--", "b.txt"); err == nil {
		t.Error("diff against base over a touched file passed")
	}
}
