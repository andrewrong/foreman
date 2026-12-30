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

// test:integrate-conflict-ref-is-default-tip (D-154, D-197): the requirement
// branch conflicts with the default branch before the push. The ref the coder
// is told to bring in is the default tip (it used to be the requirement
// branch's own tip, so the instruction changed nothing), and nothing is pushed.
func TestIntegrateConflictRefIsDefaultTip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorldWith(t, map[string]string{"a.txt": "step edit\n"})
	other := filepath.Join(t.TempDir(), "other")
	for _, args := range [][]string{{"clone", "--quiet", w.remote, other}} {
		if _, err := w.git.Run(ctx, "", args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(other, "a.txt"), []byte("main edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "main moves"}, {"push", "-q", "origin", "HEAD:refs/heads/main"}} {
		if _, err := w.git.Run(ctx, other, args...); err != nil {
			t.Fatal(err)
		}
	}
	mainTip, err := w.git.Line(ctx, w.remote, "rev-parse", "refs/heads/main")
	if err != nil {
		t.Fatal(err)
	}

	env := w.env
	env.Mirror = session.OpenMirror(w.git, session.MirrorDir(w.git.Home(), "p"))
	r := w.req(false, 0)
	r.SessionRepo = w.sess.Dir
	res, err := Run(ctx, env, r)
	if err != nil || res.Event == nil || res.Event.Name != model.EventL1Fail {
		t.Fatalf("result %+v, %v; want l1_fail for the conflict", res, err)
	}
	got, err := w.git.Line(ctx, "", "--git-dir", filepath.Join(w.sess.Dir, ".git"), "rev-parse", "--verify", "refs/foreman/default")
	if err != nil || got != mainTip {
		t.Fatalf("refs/foreman/default = %q, %v; want the default tip %s", got, err, mainTip)
	}
	tail := res.Event.LogTail
	if !strings.Contains(tail, "git merge refs/foreman/default") || strings.Contains(tail, "rebase refs/foreman/base") {
		t.Errorf("instruction is not a merge of the default tip:\n%s", tail)
	}
	if !strings.Contains(tail, "a.txt") {
		t.Errorf("instruction does not name the conflicting file:\n%s", tail)
	}
	if out, _ := w.git.Line(ctx, w.remote, "rev-parse", "--verify", "--quiet", "refs/heads/foreman/r1"); out != "" {
		t.Errorf("the conflicting branch was pushed: %s", out)
	}
}
