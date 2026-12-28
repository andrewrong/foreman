package stages

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/forge/ops"
)

// fakeForge answers PRGet from prs and deletes branches in the bare remote.
type fakeForge struct {
	e       *syncEnv
	prs     map[int]ops.PR
	deleted []string
	fail    bool
}

func (f *fakeForge) PRClose(context.Context, ops.Call, ops.Repo, int) error { return nil }

func (f *fakeForge) PRGet(_ context.Context, _ ops.Call, _ ops.Repo, n int) (ops.PR, error) {
	return f.prs[n], nil
}

func (f *fakeForge) RefDelete(_ context.Context, _ ops.Call, _ ops.Repo, branch string) error {
	if f.fail {
		return errors.New("forge unavailable")
	}
	f.deleted = append(f.deleted, branch)
	f.e.git(f.e.remote, "update-ref", "-d", "refs/heads/"+branch)
	return nil
}

// push creates branch on the remote from main with one commit writing file, and
// returns its tip.
func (e *syncEnv) push(branch, file string) string {
	e.t.Helper()
	e.git(e.work, "push", "origin", "origin/main:refs/heads/"+branch)
	e.git(e.work, "fetch", "origin")
	e.commit(branch, file, file)
	sha, err := e.r.Line(e.ctx, e.work, "rev-parse", "HEAD")
	if err != nil {
		e.t.Fatal(err)
	}
	return sha
}

// remoteBranches are the branches of the bare remote.
func (e *syncEnv) remoteBranches() []string {
	e.t.Helper()
	out, err := e.r.Run(e.ctx, e.remote, "for-each-ref", "--format=%(refname:short)", "refs/heads")
	if err != nil {
		e.t.Fatal(err)
	}
	return strings.Fields(out)
}

// test:sweep-refs-remote-branch (D-670): the remote branch of a finished
// requirement goes only when what it holds is merged: it is the head GitHub
// merged, or the target branch has it. Anything else on the remote stays.
func TestSweepRefsRemoteBranch(t *testing.T) {
	e := newSyncEnv(t)
	merged := e.push("foreman/R-p-1", "one") // squash-merged: not an ancestor of main
	e.push("foreman/R-p-2", "two")
	closed := e.push("foreman/R-p-4", "four")
	e.git(e.work, "push", "origin", "origin/main:refs/heads/foreman/R-p-3")
	e.push("foreman/manual", "m")
	e.push("feature/x", "x")
	e.cutSession()
	f := &fakeForge{e: e, prs: map[int]ops.PR{
		1: {Merged: true, Head: ops.Ref{Ref: "foreman/R-p-1", SHA: merged}},
		2: {Merged: true, Head: ops.Ref{Ref: "foreman/R-p-2", SHA: merged}}, // pushed again after the merge
		4: {State: "closed", Head: ops.Ref{Ref: "foreman/R-p-4", SHA: closed}},
	}}
	c := Cleaner{Ops: f, Integ: e.w.Integ, Mirror: e.w.Mirror}
	for _, r := range []struct {
		id      string
		dropped bool
		pr      int
	}{{"R-p-1", false, 1}, {"R-p-2", false, 2}, {"R-p-3", true, 0}, {"R-p-4", true, 4}, {"R-p-9", false, 9}} {
		if err := c.SweepRefs(e.ctx, r.id, r.dropped, r.pr); err != nil {
			t.Fatalf("%s: %v", r.id, err)
		}
	}
	slices.Sort(f.deleted)
	if want := []string{"foreman/R-p-1", "foreman/R-p-3"}; !slices.Equal(f.deleted, want) {
		t.Errorf("deleted %v, want %v", f.deleted, want)
	}
	for _, b := range []string{"foreman/R-p-2", "foreman/R-p-4", "foreman/manual", "feature/x", "main"} {
		if !slices.Contains(e.remoteBranches(), b) {
			t.Errorf("%s is gone from the remote", b)
		}
	}
	// The mirror still lists R-p-1; the remote does not, so nothing is asked.
	if err := c.SweepRefs(e.ctx, "R-p-1", false, 1); err != nil || len(f.deleted) != 2 {
		t.Errorf("already gone: err %v, deleted %v", err, f.deleted)
	}
}

// test:sweep-refs-remote-retried (D-670): a delete the forge refuses is an
// error, the local refs stay, and the next call finishes.
func TestSweepRefsRemoteRetried(t *testing.T) {
	e := newSyncEnv(t)
	tip := e.push("foreman/R-p-1", "one")
	e.cutSession()
	e.git(e.w.Integ.Path, "update-ref", "refs/heads/foreman/R-p-1", tip)
	f := &fakeForge{e: e, fail: true, prs: map[int]ops.PR{1: {Merged: true, Head: ops.Ref{Ref: "foreman/R-p-1", SHA: tip}}}}
	c := Cleaner{Ops: f, Integ: e.w.Integ, Mirror: e.w.Mirror}
	if err := c.SweepRefs(e.ctx, "R-p-1", false, 1); err == nil {
		t.Fatal("a failed remote delete was not reported")
	}
	if _, err := e.r.Run(e.ctx, e.w.Integ.Path, "rev-parse", "--verify", "refs/heads/foreman/R-p-1"); err != nil {
		t.Error("local branch removed before the remote one")
	}
	f.fail = false
	if err := c.SweepRefs(e.ctx, "R-p-1", false, 1); err != nil || !slices.Equal(f.deleted, []string{"foreman/R-p-1"}) {
		t.Errorf("retry: err %v, deleted %v", err, f.deleted)
	}
	if _, err := e.r.Run(e.ctx, e.w.Integ.Path, "rev-parse", "--verify", "--quiet", "refs/heads/foreman/R-p-1"); err == nil {
		t.Error("local branch left after the retry")
	}
}
