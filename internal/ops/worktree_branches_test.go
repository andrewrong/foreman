package ops

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// old runs git as of two weeks before the fake now, which dates the reflog.
func (r *sweepRig) old(dir string, args ...string) {
	r.t.Helper()
	env := []string{"GIT_COMMITTER_DATE=2026-12-01T12:00:00Z"}
	if _, err := Git(context.Background(), dir, env, append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...); err != nil {
		r.t.Fatal(err)
	}
}

// commitIn writes file in the checkout dir and commits it.
func (r *sweepRig) commitIn(dir, file string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(file), 0o644); err != nil {
		r.t.Fatal(err)
	}
	r.git(dir, "add", ".")
	r.old(dir, "commit", "-q", "-m", file)
}

// test:worktree-sweep-deletes-merged-agent-branches (D-670): the sweep deletes
// the worktree-agent-* and task/* branches fully merged into the target, lists
// the unmerged ones, and keeps checked-out, other and just-made branches.
func TestWorktreeSweepDeletesMergedAgentBranches(t *testing.T) {
	r := newSweepRig(t)
	agent := func(name, rel string) string {
		p := filepath.Join(r.repo, rel)
		r.old(r.repo, "worktree", "add", "-q", "-b", name, p)
		return p
	}
	swept := agent("worktree-agent-swept", ".claude/worktrees/swept") // its worktree goes in this sweep
	r.commitIn(swept, "swept.txt")
	r.git(r.repo, "merge", "-q", "--no-ff", "-m", "m", "worktree-agent-swept")
	unmerged := agent("worktree-agent-unmerged", ".claude/worktrees/unmerged")
	r.commitIn(unmerged, "unmerged.txt")
	live := agent("worktree-agent-live", ".claude/worktrees/live")
	r.old(r.repo, "branch", "worktree-agent-orphan") // left by a worktree removed earlier
	r.old(r.repo, "branch", "task/1-done")
	r.git(r.repo, "branch", "task/2-fresh") // just cut, no commit yet: someone may be about to work on it
	r.old(r.repo, "branch", "br-merged")
	r.old(r.repo, "branch", "design/v1-spec")
	r.age(swept, 24*time.Hour)
	r.age(unmerged, 24*time.Hour)

	dry := r.sweep()
	for _, want := range []string{"would delete branch worktree-agent-swept", "would delete branch worktree-agent-orphan", "would delete branch task/1-done", "keep branch worktree-agent-unmerged (not merged"} {
		if !strings.Contains(dry, want) {
			t.Errorf("dry run lacks %q:\n%s", want, dry)
		}
	}
	if !r.hasBranch("worktree-agent-orphan") || !r.hasBranch("worktree-agent-swept") {
		t.Fatal("a dry run deleted a branch")
	}

	r.opts.Apply = true
	out := r.sweep()
	for name, want := range map[string]bool{
		"worktree-agent-swept": false, "worktree-agent-orphan": false, "task/1-done": false,
		"task/2-fresh": true, "design/v1-spec": true,
		"worktree-agent-unmerged": true, "worktree-agent-live": true, "br-merged": true, "main": true,
	} {
		if r.hasBranch(name) != want {
			t.Errorf("branch %s exists=%v, want %v\n%s", name, !want, want, out)
		}
	}
	if !exists(live) || !strings.Contains(out, "keep branch worktree-agent-unmerged (not merged") {
		t.Errorf("live worktree kept=%v; unmerged branch not listed:\n%s", exists(live), out)
	}
}

// test:worktree-sweep-branch-target (D-670): with Target set, merged means
// merged into it, whatever the main worktree has checked out.
func TestWorktreeSweepBranchTarget(t *testing.T) {
	r := newSweepRig(t)
	r.old(r.repo, "branch", "dev")
	r.old(r.repo, "checkout", "-q", "-b", "other")
	r.commitIn(r.repo, "only-here.txt")
	r.old(r.repo, "branch", "task/1-not-in-dev")
	r.opts.Apply, r.opts.Target = true, "dev"
	if out := r.sweep(); !r.hasBranch("task/1-not-in-dev") || !strings.Contains(out, "keep branch task/1-not-in-dev (not merged into dev") {
		t.Errorf("merged only into the checked-out branch was deleted or not listed:\n%s", out)
	}
}
