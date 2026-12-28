package integrate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// part commits files on the session branch "work" and merges it back as step id.
func (w *world) part(id, from string, files map[string]string) (MergeResult, error) {
	w.commitOnBranch("work", from, files, id)
	w.fetchStep("work", id)
	return w.merge(id, StepRefPrefix+"steps/"+id)
}

func (w *world) session(args ...string) {
	w.t.Helper()
	must(w.r.WithIdentity(sessIdent()).Run(context.Background(), w.sess.Dir, args...))
}

func (w *world) has(rev, path string) bool {
	_, err := w.r.Run(context.Background(), w.integ.Path, "cat-file", "-e", rev+":"+path)
	return err == nil
}

// wantConflict asserts that step id is refused and the branch stays at tip.
func (w *world) wantConflict(id, tip string) {
	w.t.Helper()
	res, err := w.merge(id, StepRefPrefix+"steps/"+id)
	var ce *ConflictError
	if !errors.As(err, &ce) || len(ce.Files) == 0 {
		w.t.Fatalf("merge = %+v, %v; want a conflict naming files", res, err)
	}
	if got := w.integLine("rev-parse", "refs/heads/foreman/r1"); got != tip {
		w.t.Fatalf("branch moved to %s", got)
	}
}

// test:merge-back-raw-session-removals-leave-the-branch: a session that keeps
// its own commits after a part was merged back changes, reverts and deletes
// what that part added; all of it takes effect on the requirement branch (D-675).
func TestMergeBackRawSessionRemovalsLeaveTheBranch(t *testing.T) {
	w := newWorld(t, "main")
	first, err := w.part("s1", w.sess.Branch, map[string]string{"a.txt": "a\nadded\n", "new.txt": "1\n", "edit.txt": "1\n"})
	if err != nil {
		t.Fatal(err)
	}
	w.session("checkout", "-q", "work")
	w.session("rm", "-q", "new.txt")
	second, err := w.part("s2", "work", map[string]string{"a.txt": "a\n", "edit.txt": "2\n"})
	if err != nil {
		t.Fatal(err)
	}
	if got := w.integLine("show", second.SHA+":a.txt"); got != "a" {
		t.Errorf("a.txt = %q, the reverted line is still there", got)
	}
	if w.has(second.SHA, "new.txt") {
		t.Error("new.txt is still on the branch")
	}
	if got := w.integLine("show", second.SHA+":edit.txt"); got != "2" {
		t.Errorf("edit.txt = %q", got)
	}
	if p := w.integLine("log", "-1", "--format=%P", second.SHA); p != first.SHA {
		t.Errorf("parents = %q, want only the previous tip %s", p, first.SHA)
	}
}

// test:merge-back-leaves-the-worktree-alone: the merge is made with merge-tree
// and commit-tree; nothing is checked out (D-675).
func TestMergeBackLeavesTheWorktreeAlone(t *testing.T) {
	w := newWorld(t, "main")
	before := w.integLine("rev-parse", "HEAD")
	res, err := w.part("s1", w.sess.Branch, map[string]string{"one.txt": "1\n"})
	if err != nil {
		t.Fatal(err)
	}
	if got := w.integLine("rev-parse", "--abbrev-ref", "HEAD"); got == "foreman/r1" || w.integLine("rev-parse", "HEAD") != before {
		t.Fatalf("HEAD moved to %s (merged %s)", got, res.SHA)
	}
}

// test:merge-back-default-content-after-record-is-conflict: after a part was
// merged back, the session and the requirement branch each took in the default
// branch at a different time. The recorded head does not have that content, so
// merging from it would bring back what the default branch removed (D-675).
func TestMergeBackDefaultContentAfterRecordIsConflict(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, "main")
	if _, err := w.part("s1", w.sess.Branch, map[string]string{"one.txt": "1\n"}); err != nil {
		t.Fatal(err)
	}
	other := w.otherClone()
	w.moveMain(other, map[string]string{"gone.txt": "x\n"})
	must(w.integ.SessionDefault(ctx, w.sess.Dir))
	w.session("checkout", "-q", "work")
	w.session("merge", "-q", "--no-edit", DefaultRef)
	w.commitOnBranch("work", "work", map[string]string{"two.txt": "2\n"}, "s2")
	w.fetchStep("work", "s2")
	w.session("-C", other, "rm", "-q", "gone.txt")
	w.moveMain(other, nil)
	tip := must(w.integ.SyncBranch(ctx, "r1"))
	w.wantConflict("s2", tip)

	// The conflict instruction (rebase onto the requirement branch) resolves it.
	must(w.integ.SessionBase(ctx, w.sess.Dir, "r1"))
	w.session("checkout", "-q", "work")
	w.session("rebase", "-q", BaseRef)
	w.fetchStep("work", "s2")
	res, err := w.merge("s2", StepRefPrefix+"steps/s2")
	if err != nil || w.has(res.SHA, "gone.txt") || !w.has(res.SHA, "two.txt") {
		t.Fatalf("after the rebase = %+v, %v", res, err)
	}
}

// crissCross makes two unrelated commits A (on the default branch) and B, both
// fetched into the session repo; the returned func makes their merge the
// default branch and syncs it into the requirement branch.
func (w *world) crissCross() (merge func(), sync func() string) {
	w.t.Helper()
	ctx := context.Background()
	other := w.otherClone()
	w.session("-C", other, "checkout", "-q", "-b", "side", "origin/main")
	writeFiles(w.t, other, map[string]string{"b.txt": "b\n"})
	w.session("-C", other, "add", "-A")
	w.session("-C", other, "commit", "-q", "-m", "B")
	w.moveMain(other, map[string]string{"a2.txt": "a\n"})
	must(w.integ.SessionDefault(ctx, w.sess.Dir))
	w.session("fetch", "-q", other, "side")
	bSHA := must(w.r.Line(ctx, w.sess.Dir, "rev-parse", "FETCH_HEAD"))
	merge = func() {
		w.session("checkout", "-q", "work")
		w.session("merge", "-q", "--no-edit", DefaultRef)
		w.session("merge", "-q", "--no-edit", bSHA)
	}
	sync = func() string {
		w.session("-C", other, "merge", "-q", "--no-edit", "side")
		must(w.r.Run(ctx, other, "push", "-q", "origin", "HEAD:refs/heads/main"))
		mustErr(w.t, w.mirror.Update(ctx))
		mustErr(w.t, w.integ.SyncFromMirror(ctx))
		return must(w.integ.SyncBranch(ctx, "r1"))
	}
	return merge, sync
}

func (w *world) bases(a, id string) int {
	return len(strings.Fields(must(w.r.Run(context.Background(), w.integ.Path, "merge-base", "--all", a, StepRefPrefix+"steps/"+id))))
}

// test:merge-back-record-covers-two-merge-bases: several merge bases that are
// all part of the recorded head: the merge starts at the record (D-675).
func TestMergeBackRecordCoversTwoMergeBases(t *testing.T) {
	w := newWorld(t, "main")
	w.session("checkout", "-q", "-B", "work", w.sess.Branch)
	merge, sync := w.crissCross()
	merge()
	if _, err := w.part("s1", "work", map[string]string{"one.txt": "1\n"}); err != nil {
		t.Fatal(err)
	}
	tip := sync()
	w.session("checkout", "-q", "work")
	w.session("rm", "-q", "one.txt")
	w.commitOnBranch("work", "work", map[string]string{"two.txt": "2\n"}, "s2")
	w.fetchStep("work", "s2")
	if n := w.bases(tip, "s2"); n != 2 {
		t.Fatalf("setup: %d merge bases", n)
	}
	res, err := w.merge("s2", StepRefPrefix+"steps/s2")
	if err != nil || w.has(res.SHA, "one.txt") || !w.has(res.SHA, "two.txt") || !w.has(res.SHA, "b.txt") {
		t.Fatalf("merge = %+v, %v", res, err)
	}
}

// test:merge-back-record-outside-two-merge-bases-is-conflict: several merge
// bases the recorded head does not have: neither the record nor git's choice is
// right for both, so it is a conflict (D-675).
func TestMergeBackRecordOutsideTwoMergeBasesIsConflict(t *testing.T) {
	w := newWorld(t, "main")
	if _, err := w.part("s1", w.sess.Branch, map[string]string{"one.txt": "1\n"}); err != nil {
		t.Fatal(err)
	}
	merge, sync := w.crissCross()
	merge()
	w.commitOnBranch("work", "work", map[string]string{"two.txt": "2\n"}, "s2")
	w.fetchStep("work", "s2")
	tip := sync()
	if n := w.bases(tip, "s2"); n != 2 {
		t.Fatalf("setup: %d merge bases", n)
	}
	w.wantConflict("s2", tip)
}

// test:merge-back-newest-record-rewritten-is-conflict: the session rewrote the
// commit the newest part was merged from, so only an older record is left;
// merging from it would keep what the session removed since (D-675).
func TestMergeBackNewestRecordRewrittenIsConflict(t *testing.T) {
	w := newWorld(t, "main")
	if _, err := w.part("s1", w.sess.Branch, map[string]string{"one.txt": "1\n"}); err != nil {
		t.Fatal(err)
	}
	second, err := w.part("s2", "work", map[string]string{"a.txt": "a\nadded\n"})
	if err != nil {
		t.Fatal(err)
	}
	w.session("checkout", "-q", "work")
	w.session("commit", "-q", "--amend", "-m", "rewritten")
	w.commitOnBranch("work", "work", map[string]string{"a.txt": "a\n"}, "s3")
	w.fetchStep("work", "s3")
	w.wantConflict("s3", second.SHA)
}

// test:merge-back-rewritten-part-is-conflict: the session rebased the squashed
// part onto a moved default branch, so it carries a copy of it that the branch
// does not have; removing something from that copy must not be lost (D-675).
func TestMergeBackRewrittenPartIsConflict(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, "main")
	first, err := w.part("s1", w.sess.Branch, map[string]string{"a.txt": "a\nadded\n"})
	if err != nil {
		t.Fatal(err)
	}
	must(w.integ.SessionBase(ctx, w.sess.Dir, "r1"))
	w.session("checkout", "-q", "-B", "work", BaseRef)
	w.moveMain(w.otherClone(), map[string]string{"x.txt": "x\n"})
	must(w.integ.SessionDefault(ctx, w.sess.Dir))
	w.session("rebase", "-q", DefaultRef)
	w.commitOnBranch("work", "work", map[string]string{"a.txt": "a\n"}, "s2")
	w.fetchStep("work", "s2")
	w.wantConflict("s2", first.SHA)
}

// test:merge-back-recorded-head-gone: the commit a part was merged from has
// been pruned; a session that starts from the branch merges as usual (D-675).
func TestMergeBackRecordedHeadGone(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, "main")
	if _, err := w.part("s1", w.sess.Branch, map[string]string{"one.txt": "1\n"}); err != nil {
		t.Fatal(err)
	}
	h1 := w.integLine("rev-parse", StepRefPrefix+"steps/s1")
	must(w.integ.SessionBase(ctx, w.sess.Dir, "r1"))
	// Drop what still keeps it (the branch cleanup of D-670 does the same).
	w.integLine("update-ref", "-d", StepRefPrefix+"steps/s1")
	w.integLine("update-ref", "-d", "refs/foreman/head/steps/s1")
	_ = os.Remove(filepath.Join(w.integ.Path, ".git", "FETCH_HEAD"))
	must(w.r.Run(ctx, w.integ.Path, "-c", "gc.reflogExpire=now", "-c", "gc.reflogExpireUnreachable=now",
		"gc", "--quiet", "--prune=now"))
	if _, err := w.r.Run(ctx, w.integ.Path, "cat-file", "-e", h1); err == nil {
		t.Fatal("setup: the recorded head is still there")
	}
	res, err := w.part("s2", BaseRef, map[string]string{"two.txt": "2\n"})
	if err != nil || !w.has(res.SHA, "one.txt") || !w.has(res.SHA, "two.txt") {
		t.Fatalf("merge = %+v, %v", res, err)
	}
}
