package check

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// moveMain is another requirement landing on main: it commits files to the
// remote's main.
func (w *world) moveMain(files map[string]string) {
	w.t.Helper()
	ctx := context.Background()
	remote := filepath.Join(w.root, "remote.git")
	dir := filepath.Join(w.t.TempDir(), "other")
	if _, err := w.git.Run(ctx, "", "clone", "--quiet", remote, dir); err != nil {
		w.t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			w.t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "main moves"}, {"push", "-q", "origin", "HEAD:refs/heads/main"}} {
		if _, err := w.git.Run(ctx, dir, args...); err != nil {
			w.t.Fatal(err)
		}
	}
}

func (w *world) withMirror() Env {
	env := w.env
	env.Mirror = session.OpenMirror(w.git, session.MirrorDir(w.git.Home(), "p"))
	return env
}

// test:check-syncs-main-before-l0 (D-154): the session branch was cut before
// main declared something the L0 needs (R-optdesk-23: pnpm in mise.toml). The
// program merges main into the head and L0 passes without a coder; the event
// still names the session head.
func TestCheckSyncsMainBeforeL0(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	w.commit(map[string]string{"step.txt": "step\n"})
	head, _ := w.git.Line(ctx, w.sess.Dir, "rev-parse", "HEAD")
	w.moveMain(map[string]string{"toolchain.txt": "declared after the branch was cut\n"})
	r := w.req()
	r.Commands = [][]string{{"test", "-f", "toolchain.txt"}}

	if ev, err := Run(ctx, w.env, r); err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("without the sync: %+v, %v; want the stale-base failure this fix removes", ev, err)
	}
	ev, err := Run(ctx, w.withMirror(), r)
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("with the sync: %+v, %v; want check_pass", ev, err)
	}
	if ev.Head != head {
		t.Errorf("event head %s, want the session head %s", ev.Head, head)
	}
	if got, _ := w.git.Line(ctx, w.sess.Dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("session repo moved to %s: the sync must not touch it", got)
	}
}

// test:check-base-conflict-uses-base-ref (D-154, D-150): a real conflict with
// main is check_fail naming the files, and the session repo gets the base ref.
func TestCheckBaseConflictUsesBaseRef(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, map[string]string{"shared.txt": "base\n"})
	ctx := context.Background()
	w.commit(map[string]string{"shared.txt": "step edit\n"})
	w.moveMain(map[string]string{"shared.txt": "main edit\n"})
	ev, err := Run(ctx, w.withMirror(), w.req())
	if err != nil || ev.Name != model.EventCheckFail || len(ev.FailingTests) != 1 || ev.FailingTests[0] != "base-merge conflict" {
		t.Fatalf("event %+v, %v; want check_fail base-merge conflict", ev, err)
	}
	for _, want := range []string{"shared.txt", integrate.DefaultRef} {
		if !strings.Contains(ev.LogTail, want) {
			t.Errorf("log tail lacks %q:\n%s", want, ev.LogTail)
		}
	}
	if _, err := w.git.Line(ctx, "", "--git-dir", filepath.Join(w.sess.Dir, ".git"), "rev-parse", "--verify", integrate.DefaultRef); err != nil {
		t.Errorf("session repo has no %s: %v", integrate.DefaultRef, err)
	}
}
