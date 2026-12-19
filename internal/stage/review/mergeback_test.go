package review

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
)

// advanceMain (test setup only) lands a commit on the remote's main, as
// another requirement's merge would.
func (w *world) advanceMain(file, body string) string {
	w.t.Helper()
	ctx := context.Background()
	work := filepath.Join(w.root, "work")
	if err := os.WriteFile(filepath.Join(work, file), []byte(body), 0o600); err != nil {
		w.t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "other requirement"}, {"push", "-q", filepath.Join(w.root, "remote.git"), "HEAD:refs/heads/main"}} {
		if _, err := w.git.Run(ctx, work, args...); err != nil {
			w.t.Fatal(err)
		}
	}
	return strings.TrimSpace(w.mustLine(work, "rev-parse", "HEAD"))
}

func (w *world) mustLine(dir string, args ...string) string {
	w.t.Helper()
	out, err := w.git.Line(context.Background(), dir, args...)
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

// The session branch was cut from an old main and main then changed the same
// file elsewhere: the program applies the step on the new main itself, no
// model call and no conflict event.
func TestMergeBackCleanAfterMainMoved(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.commit("a.txt", "top\na\n")
	newMain := w.advanceMain("a.txt", "a\nbottom\n")
	ev, err := Run(ctx, w.env, w.request(approve, true))
	if err != nil || ev.Name != model.EventReviewApprove {
		t.Fatalf("event %+v err %v", ev, err)
	}
	if got := w.mustLine(w.integ.Path, "show", ev.Head+":a.txt"); got != "top\na\nbottom" {
		t.Fatalf("merged a.txt = %q, want both changes", got)
	}
	if p := w.mustLine(w.integ.Path, "rev-parse", ev.Head+"^"); p != newMain {
		t.Fatalf("squash parent %s, want the new main %s", p, newMain)
	}
}

// A true conflict: the session repo gets the target as refs/foreman/base, the
// event names the files and says what to run, and the coder can follow it
// inside the repo; the next merge-back then goes through.
func TestMergeBackConflictHandsCoderTheBase(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.commit("a.txt", "from step\n")
	newMain := w.advanceMain("a.txt", "from main\n")
	ev, err := Run(ctx, w.env, w.request(approve, true))
	if err != nil || ev.Name != model.EventMergeBackConfl {
		t.Fatalf("event %+v err %v", ev, err)
	}
	if !strings.HasPrefix(ev.Detail, "real content conflict") || !strings.Contains(ev.LogTail, "a.txt") ||
		!strings.Contains(ev.LogTail, "git rebase "+integrate.BaseRef) || len(ev.FailingTests) != 1 {
		t.Fatalf("event lacks the conflict files or the instruction: %+v", ev)
	}
	gd := filepath.Join(w.sess.Dir, ".git")
	if got := w.mustLine("", "--git-dir", gd, "rev-parse", integrate.BaseRef); got != newMain {
		t.Fatalf("session %s = %s, want the new main %s", integrate.BaseRef, got, newMain)
	}
	// What the coder does: rebase onto the ref, resolve, continue.
	if _, err := w.git.Run(ctx, w.sess.Dir, "rebase", integrate.BaseRef); err == nil {
		t.Fatal("rebase unexpectedly clean")
	}
	if err := os.WriteFile(filepath.Join(w.sess.Dir, "a.txt"), []byte("from main\nfrom step\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"-c", "core.editor=true", "rebase", "--continue"}} {
		if _, err := w.git.Run(ctx, w.sess.Dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	ev2, err := Run(ctx, w.env, w.request(approve, true))
	if err != nil || ev2.Name != model.EventReviewApprove {
		t.Fatalf("after the coder resolved it: %+v err %v", ev2, err)
	}
}

// test:review-merge-back-base-branch-local (D-538): the session repo re-cloned
// after a merge-back has a local base branch at the fork point, which is the
// new main the squash was applied on.
func TestReviewMergeBackBaseBranchLocal(t *testing.T) {
	w := newWorld(t)
	w.commit("a.txt", "top\na\n")
	newMain := w.advanceMain("later.txt", "later\n")
	if ev, err := Run(context.Background(), w.env, w.request(approve, true)); err != nil || ev.Name != model.EventReviewApprove {
		t.Fatalf("event %+v err %v", ev, err)
	}
	if got := w.mustLine(w.sess.Dir, "rev-parse", "main"); got != newMain {
		t.Errorf("main in the re-cloned session repo is %s, want %s", got, newMain)
	}
}
