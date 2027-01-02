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

// crissCross builds the history of R-pi-agent-lab-102 (D-672): the first part is
// merged back and the session re-cloned; during the next part main moves and is
// merged twice with two different commits, into the requirement branch (the
// sync before a coder round, D-413) and into the session branch (the coder,
// D-154), so the two have two merge bases. It returns the requirement branch tip.
func crissCross(t *testing.T, w *world) string {
	t.Helper()
	ctx := context.Background()
	must := func(args ...string) {
		t.Helper()
		if _, err := w.git.Run(ctx, w.sess.Dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	part := func(body, note string) {
		t.Helper()
		w.commit("x.txt", body)
		must("commit", "--amend", "-q", "-m", "coder x.txt\n\nPR-Body: "+note)
	}
	part("one\n", "part one")
	if ev, err := Run(ctx, w.env, w.request(approve, true)); err != nil || ev.Name != model.EventReviewApprove {
		t.Fatalf("first part: %+v err %v", ev, err)
	}
	part("one\nthree\n", "part three")
	w.advanceMain("m.txt", "main\n")
	if err := w.env.Mirror.Update(ctx); err != nil {
		t.Fatal(err)
	}
	if err := w.integ.SyncFromMirror(ctx); err != nil {
		t.Fatal(err)
	}
	tip, err := w.integ.SyncBranch(ctx, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.integ.SessionDefault(ctx, w.sess.Dir); err != nil {
		t.Fatal(err)
	}
	must("merge", "-q", "--no-ff", "-m", "merge main", integrate.DefaultRef)
	w.commit("m.txt", "main, adjusted by the coder\n")
	return tip
}

// test:review-merge-back-after-both-sides-merged-main (D-672): the merge-back
// after the two merges of main applies only what the coder changed; a single one
// of the two merge bases as the squash base conflicts on files that are not.
func TestReviewMergeBackAfterBothSidesMergedMain(t *testing.T) {
	w := newWorld(t)
	tip := crissCross(t, w)
	ev, err := Run(context.Background(), w.env, w.request(approve, true))
	if err != nil || ev.Name != model.EventReviewApprove {
		t.Fatalf("event %+v err %v", ev, err)
	}
	for file, want := range map[string]string{"x.txt": "one\nthree", "m.txt": "main, adjusted by the coder"} {
		if got := w.mustLine(w.integ.Path, "show", ev.Head+":"+file); got != want {
			t.Errorf("%s = %q, want %q", file, got, want)
		}
	}
	if p := w.mustLine(w.integ.Path, "rev-parse", ev.Head+"^"); p != tip {
		t.Errorf("squash parent %s, want the requirement branch tip %s", p, tip)
	}
	if msg := w.mustLine(w.integ.Path, "log", "-1", "--format=%B", ev.Head); !strings.Contains(msg, "PR-Body: part three") || strings.Contains(msg, "PR-Body: part one") {
		t.Errorf("the squash carries the wrong PR-Body lines:\n%s", msg)
	}
}

// test:review-merge-back-two-merge-bases-real-conflict (D-672): with the same two
// merge bases, a change the requirement branch and the coder both made to one
// line is still a conflict and nothing is merged.
func TestReviewMergeBackTwoMergeBasesRealConflict(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	crissCross(t, w)
	w.mustLine(w.integ.Path, "checkout", "-q", "--force", "foreman/r1") // SyncBranch moved only the ref
	if err := os.WriteFile(filepath.Join(w.integ.Path, "x.txt"), []byte("one\nother\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	seed := []string{"-c", "user.name=seed", "-c", "user.email=seed@users.noreply.example"}
	w.mustLine(w.integ.Path, append(seed, "commit", "-q", "-a", "-m", "another step")...)
	tip := w.mustLine(w.integ.Path, "rev-parse", "refs/heads/foreman/r1")
	ev, err := Run(ctx, w.env, w.request(approve, true))
	if err != nil || ev.Name != model.EventMergeBackConfl || ev.Detail != "real content conflict in: x.txt" {
		t.Fatalf("event %+v err %v, want a conflict in x.txt only", ev, err)
	}
	if got := w.mustLine(w.integ.Path, "rev-parse", "refs/heads/foreman/r1"); got != tip {
		t.Errorf("requirement branch moved to %s on a conflict", got)
	}
}

// test:merge-back-conflict-names-cause (D-741): a session that rewrote a commit
// already on the requirement branch leaves no file to name; the conflict says
// so instead of ending in an empty list.
func TestMergeBackConflictNamesCause(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.commit("a.txt", "from step\n")
	if ev, err := Run(ctx, w.env, w.request(approve, true)); err != nil || ev.Name != model.EventReviewApprove {
		t.Fatalf("first merge-back: %+v %v", ev, err)
	}
	w.mustLine(w.sess.Dir, "commit", "--amend", "-q", "-m", w.mustLine(w.sess.Dir, "log", "-1", "--format=%B")+"\nreworded")
	ev, err := Run(ctx, w.env, w.request(approve, true))
	if err != nil || ev.Name != model.EventMergeBackConfl {
		t.Fatalf("event %+v err %v", ev, err)
	}
	if !strings.Contains(ev.Detail, "没有内容不同的文件") || !strings.Contains(ev.LogTail, "no file differs") {
		t.Fatalf("the cause is not said: %q / %q", ev.Detail, ev.LogTail)
	}
}
