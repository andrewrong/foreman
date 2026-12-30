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

// moveMain commits file=body on the default branch of the remote, the way a
// merge of another pull request would.
func (w *world) moveMain(file, body string) {
	w.t.Helper()
	ctx := context.Background()
	other := filepath.Join(w.t.TempDir(), "other")
	if _, err := w.git.Run(ctx, "", "clone", "--quiet", w.remote, other); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, file), []byte(body), 0o600); err != nil {
		w.t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "main moves"}, {"push", "-q", "origin", "HEAD:refs/heads/main"}} {
		if _, err := w.git.Run(ctx, other, args...); err != nil {
			w.t.Fatal(err)
		}
	}
}

// test:ci-wait-pr-conflict-detected (D-362 4): a pull request that GitHub
// reports as not mergeable while it waits for CI is merge_conflict on the next
// poll, with the files and the instruction the coder needs (B71-B73), instead
// of waiting out CI and failing at the merge.
func TestCiWaitPrConflictDetected(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	notMergeable, mergeable := false, true
	setup := func(t *testing.T) (*world, Env, Request) {
		w := newWorldWith(t, map[string]string{"a.txt": "step edit\n"})
		env := w.env
		env.Mirror = session.OpenMirror(w.git, session.MirrorDir(w.git.Home(), "p"))
		if res, err := Run(ctx, env, w.req(false, 0)); err != nil || res.PR != 7 {
			t.Fatalf("open: %+v %v", res, err)
		}
		r := w.req(false, 7)
		r.PushedHead, r.SessionRepo = w.headSHA, w.sess.Dir
		return w, env, r
	}

	t.Run("conflicting pull request", func(t *testing.T) {
		w, env, r := setup(t)
		w.moveMain("a.txt", "main edit\n")
		w.gh.pr.Mergeable = &notMergeable
		w.gh.checks = nil // CI has not even started: the conflict is reported first
		res, err := Run(ctx, env, r)
		ev := res.Event
		if err != nil || ev == nil || ev.Name != model.EventMergeConflict || !ev.Conflict || ev.PR != 7 || ev.Head != w.headSHA {
			t.Fatalf("result %+v, %v; want merge_conflict for PR 7", res, err)
		}
		if len(ev.FailingTests) != 1 || ev.FailingTests[0] != "base-merge conflict" || !strings.Contains(ev.LogTail, "a.txt") || !strings.Contains(ev.LogTail, "git merge refs/foreman/default") {
			t.Errorf("the coder gets %v / %q; want the base-merge finding naming a.txt and the merge instruction", ev.FailingTests, ev.LogTail)
		}
	})
	t.Run("mergeable or unknown is not a conflict", func(t *testing.T) {
		w, env, r := setup(t)
		w.moveMain("a.txt", "main edit\n")
		for _, m := range []*bool{&mergeable, nil} { // nil: GitHub has not computed it yet
			w.gh.pr.Mergeable = m
			if res, err := Run(ctx, env, r); err != nil || res.Event != nil {
				t.Fatalf("mergeable=%v: %+v, %v; want no event", m, res.Event, err)
			}
		}
	})
	t.Run("GitHub says conflict but the local merge is clean", func(t *testing.T) {
		w, env, r := setup(t)
		w.moveMain("c.txt", "unrelated\n")
		w.gh.pr.Mergeable = &notMergeable
		if res, err := Run(ctx, env, r); err != nil || res.Event != nil {
			t.Fatalf("%+v, %v; want to keep waiting (a clean local merge is not a conflict)", res.Event, err)
		}
	})
}
