package check

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// baseAheadWorld is a world whose requirement touched sum.go while the owner
// moved main on (later.txt), with the integration directory on a requirement
// branch. It returns the fork point (the base the requirement was cut from).
func baseAheadWorld(t *testing.T) (*world, string) {
	t.Helper()
	ctx := context.Background()
	w := newWorldSeeded(t, nil, map[string]string{"sum.go": sumGo("a - b"), "a.txt": "a\n"})
	fork, err := w.git.Line(ctx, w.sess.Dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	w.moveMain(map[string]string{"later.txt": "later\n"})
	m := session.OpenMirror(w.git, session.MirrorDir(w.git.Home(), "p"))
	if err := m.Update(ctx); err != nil {
		t.Fatal(err)
	}
	if err := w.integ.SyncFromMirror(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := w.git.Run(ctx, w.integ.Path, "checkout", "--quiet", "-B", "foreman/r1", w.fetchHead()); err != nil {
		t.Fatal(err)
	}
	return w, fork
}

// test:check-base-branch-local (D-538): `git diff --quiet main -- <file>` is the
// form the submit skill teaches for an acceptance command. In the L0 and
// acceptance checkouts the local base branch is the fork point of the
// requirement, so an untouched file passes (whatever main did since) and a
// touched one fails.
func TestCheckBaseBranchLocal(t *testing.T) {
	t.Parallel()
	w, _ := baseAheadWorld(t)
	ctx := context.Background()
	const untouched, touched = "git diff --quiet main -- later.txt a.txt", "git diff --quiet main -- sum.go"
	for _, c := range []struct {
		name, cmd string
		want      string
	}{{"untouched", untouched, model.EventCheckPass}, {"touched", touched, model.EventCheckFail}} {
		r := w.req()
		r.Acceptance = []AcceptanceItem{{ID: "A1", Command: c.cmd}}
		ev, err := Run(ctx, w.env, r)
		if err != nil || ev.Name != c.want {
			t.Errorf("acceptance %s: %+v, %v, want %s", c.name, ev, err, c.want)
		}
		r = w.req()
		r.Commands = [][]string{strings.Fields(c.cmd)}
		ev, err = Run(ctx, w.env, r)
		if err != nil || ev.Name != c.want {
			t.Errorf("l0 %s: %+v, %v, want %s", c.name, ev, err, c.want)
		}
	}
}

// test:check-base-branch-baseline (D-538): the checkout the failing tests are
// rerun in (the base) also has the local base branch, at the base itself.
func TestCheckBaseBranchBaseline(t *testing.T) {
	t.Parallel()
	w, fork := baseAheadWorld(t)
	ctx := context.Background()
	pol, cleanup, err := sandboxFor(ctx, w.env, "r1", w.req().RunDir, "base", fork, false, false)
	defer cleanup()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := w.git.Line(ctx, pol.SessionRepo(), "rev-parse", "main"); err != nil || got != fork {
		t.Errorf("main in the base checkout is %q (%v), want %s", got, err, fork)
	}
}
