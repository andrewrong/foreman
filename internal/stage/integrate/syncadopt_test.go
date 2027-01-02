package integrate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// otherCheckout is a second party's clone of the remote with the requirement
// branch checked out: what GitHub's update-branch (or a person) acts from.
func (w *world) otherCheckout() string {
	w.t.Helper()
	ctx := context.Background()
	dir := filepath.Join(w.t.TempDir(), "other")
	if _, err := w.git.Run(ctx, "", "clone", "--quiet", w.remote, dir); err != nil {
		w.t.Fatal(err)
	}
	w.in(dir, []string{"checkout", "--quiet", "-B", "foreman/r1", "origin/foreman/r1"})
	return dir
}

func (w *world) in(dir string, argv ...[]string) {
	w.t.Helper()
	for _, args := range argv {
		if _, err := w.git.Run(context.Background(), dir, args...); err != nil {
			w.t.Fatalf("git %v: %v", args, err)
		}
	}
}

// test:publish-adopts-remote-before-base-merge (D-333): a branch that is on
// GitHub is adopted before the local base merge. Here GitHub's copy already holds
// a resolved merge of the default branch; merging the default branch locally
// would hand the coder a conflict that is already solved on the remote.
func TestPublishAdoptsRemoteBeforeBaseMerge(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorldWith(t, map[string]string{"a.txt": "step edit\n"})
	if res, err := Run(ctx, w.env, w.req(false, 0)); err != nil || res.PR != 7 {
		t.Fatalf("first run: %+v %v", res, err)
	}
	other := w.otherCheckout()
	w.in(other, []string{"checkout", "--quiet", "-B", "side", "origin/main"})
	if err := os.WriteFile(filepath.Join(other, "a.txt"), []byte("main edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.in(other, []string{"commit", "-q", "-a", "-m", "main moves"},
		[]string{"push", "-q", "origin", "HEAD:refs/heads/main"},
		[]string{"checkout", "--quiet", "foreman/r1"})
	if _, err := w.git.Run(ctx, other, "merge", "--no-edit", "side"); err == nil { // the real conflict, resolved next
		t.Fatal("setup: the merge was expected to conflict")
	}
	if err := os.WriteFile(filepath.Join(other, "a.txt"), []byte("resolved\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.in(other, []string{"commit", "-q", "-a", "-m", "resolve on github"}, []string{"push", "-q", "origin", "HEAD:refs/heads/foreman/r1"})
	remoteTip, _ := w.git.Line(ctx, w.remote, "rev-parse", "refs/heads/foreman/r1")

	env := w.env
	env.Mirror = session.OpenMirror(w.git, session.MirrorDir(w.git.Home(), "p"))
	res, err := Run(ctx, env, w.req(false, 7))
	if err != nil {
		t.Fatal(err)
	}
	if res.Event != nil && res.Event.Name == model.EventL1Fail {
		t.Fatalf("a conflict that the remote branch already resolved reached the coder: %+v", res.Event)
	}
	if local, _ := w.integ.BranchSHA(ctx, "r1"); local != remoteTip || res.Head != remoteTip {
		t.Fatalf("local %s, result head %s; want the remote tip %s", local, res.Head, remoteTip)
	}
	if got, _ := w.git.Line(ctx, w.remote, "rev-parse", "refs/heads/foreman/r1"); got != remoteTip {
		t.Errorf("remote branch moved to %s", got)
	}
}

// test:publish-equal-tree-divergence-adopts-remote (D-333): the local branch and
// the remote one hold different commits with the same tree (two equivalent base
// merges). The remote tip is adopted and the run goes on; nothing is handed off.
func TestPublishEqualTreeDivergenceAdoptsRemote(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t)
	if res, err := Run(ctx, w.env, w.req(false, 0)); err != nil || res.PR != 7 {
		t.Fatalf("first run: %+v %v", res, err)
	}
	pushed, _ := w.integ.BranchSHA(ctx, "r1")
	other := w.otherCheckout()
	w.in(other, []string{"commit", "-q", "--allow-empty", "-m", "merge main (github)"}, []string{"push", "-q", "origin", "HEAD:refs/heads/foreman/r1"})
	remoteTip, _ := w.git.Line(ctx, w.remote, "rev-parse", "refs/heads/foreman/r1")
	tree, _ := w.git.Line(ctx, w.integ.Path, "rev-parse", pushed+"^{tree}")
	local, err := w.git.Line(ctx, w.integ.Path, "commit-tree", tree, "-p", pushed, "-m", "merge main (local)")
	if err != nil {
		t.Fatal(err)
	}
	w.in(w.integ.Path, []string{"update-ref", "refs/heads/foreman/r1", local, pushed})

	res, err := Run(ctx, w.env, w.req(false, 7))
	if err != nil {
		t.Fatalf("equal-tree divergence was handed off: %v", err)
	}
	if got, _ := w.integ.BranchSHA(ctx, "r1"); got != remoteTip || res.Head != remoteTip {
		t.Fatalf("local %s, result head %s; want the remote tip %s", got, res.Head, remoteTip)
	}

	// D-741: a pull request showing another head
	// while the remote branch has foreman's is only GitHub lagging.
	w.gh.pr.Head.SHA = strings.Repeat("0", 40)
	r := w.req(true, 7)
	r.PushedHead = remoteTip
	res, err = Run(ctx, w.env, r)
	if err != nil || res.Event == nil || res.Event.Name != model.EventDeadlinePassed || res.Head != remoteTip {
		t.Fatalf("lagging pull request: %+v %v", res, err)
	}
}

// A branch whose remote history differs in content stays a hand-off, also when
// the adopt happens before the local work.
func TestPublishDifferentTreeDivergenceStillHandsOff(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t)
	if res, err := Run(ctx, w.env, w.req(false, 0)); err != nil || res.PR != 7 {
		t.Fatalf("first run: %+v %v", res, err)
	}
	other := w.otherCheckout()
	w.in(other, []string{"checkout", "--quiet", "-B", "foreman/r1", "origin/main"})
	if err := os.WriteFile(filepath.Join(other, "outside.txt"), []byte("by a person\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.in(other, []string{"add", "-A"}, []string{"commit", "-q", "-m", "rewritten"}, []string{"push", "-q", "--force", "origin", "HEAD:refs/heads/foreman/r1"})
	remoteTip, _ := w.git.Line(ctx, w.remote, "rev-parse", "refs/heads/foreman/r1")
	// Local work on top of the pushed head, so the heads differ and a publish happens.
	pushed, _ := w.integ.BranchSHA(ctx, "r1")
	tree, _ := w.git.Line(ctx, w.integ.Path, "rev-parse", pushed+"^{tree}")
	local, _ := w.git.Line(ctx, w.integ.Path, "commit-tree", tree, "-p", pushed, "-m", "more local work")
	w.in(w.integ.Path, []string{"update-ref", "refs/heads/foreman/r1", local, pushed})

	_, err := Run(ctx, w.env, w.req(false, 7))
	reason, ok := model.ActionReason(err)
	if !ok || !strings.Contains(reason, "foreman 之外被改动") {
		t.Fatalf("error = %v, want needs-action naming the outside change", err)
	}
	if got, _ := w.git.Line(ctx, w.remote, "rev-parse", "refs/heads/foreman/r1"); got != remoteTip {
		t.Fatalf("remote branch = %s, want it left at %s", got, remoteTip)
	}
}

// A branch that was never pushed has nothing to adopt: no fetch of it is made.
func TestPublishFetchesNothingForABranchNeverPushed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t)
	env := w.env
	env.Mirror = session.OpenMirror(w.git, session.MirrorDir(w.git.Home(), "p"))
	if res, err := Run(ctx, env, w.req(false, 0)); err != nil || res.PR != 7 {
		t.Fatalf("first run: %+v %v", res, err)
	}
	if n := w.fetches.count(); n != 0 {
		t.Errorf("%d fetches of the requirement branch before its first push", n)
	}
}
