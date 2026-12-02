package integrate

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/workspace/git"
)

// test:merge-back-keeps-default-merge (D-197): the coder resolves a conflict
// with the default branch by merging DefaultRef into its step branch and
// combining both edits. The squash merge-back must leave the requirement
// branch containing the default tip, otherwise the sync before the push
// merges the default branch again and meets the same conflict.
func TestMergeBackKeepsDefaultMerge(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, "main")
	s := w.r.WithIdentity(sessIdent())
	w.commitOnBranch("step/s1", w.sess.Branch, map[string]string{"a.txt": "pr edit\n"}, "s1 edits a.txt")
	w.fetchStep("step/s1", "s1")
	if _, err := w.merge("s1", StepRefPrefix+"steps/s1"); err != nil {
		t.Fatal(err)
	}
	w.moveMain(w.otherClone(), map[string]string{"a.txt": "main edit\n"})
	if _, err := w.integ.SyncBranch(ctx, "r1"); err == nil {
		t.Fatal("setup: the branch must conflict with the moved default branch")
	} else {
		var ce *ConflictError
		if !errors.As(err, &ce) {
			t.Fatalf("setup: %v", err)
		}
	}

	// The coder: take the default tip into the session repo, merge, combine.
	if _, err := w.integ.SessionDefault(ctx, w.sess.Dir); err != nil {
		t.Fatal(err)
	}
	must(s.Run(ctx, w.sess.Dir, "checkout", "--quiet", "step/s1"))
	if _, err := s.Run(ctx, w.sess.Dir, "merge", "--no-edit", "-X", "theirs", DefaultRef); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, w.sess.Dir, map[string]string{"a.txt": "main edit and pr edit\n"})
	must(s.Run(ctx, w.sess.Dir, "add", "-A"))
	must(s.Run(ctx, w.sess.Dir, "commit", "-q", "-m", "combine"))
	w.fetchStep("step/s1", "s2")

	res, err := w.merge("s2", StepRefPrefix+"steps/s2")
	if err != nil {
		t.Fatal(err)
	}
	if behind, err := w.integ.BehindBase(ctx, res.SHA); err != nil || behind {
		t.Fatalf("requirement tip still lacks the default branch: %v, %v", behind, err)
	}
	if got := w.integLine("show", res.SHA+":a.txt"); got != "main edit and pr edit" {
		t.Fatalf("a.txt = %q", got)
	}
	if _, err := w.integ.SyncBranch(ctx, "r1"); err != nil {
		t.Fatalf("sync before the push meets a conflict again: %v", err)
	}
}

// test:step-base-ignores-default-history (D-197): the requirement branch has
// the default branch as a second parent after a sync merge. A commit on the
// default branch that happens to carry a Step-Head line (a squash merge of an
// earlier pull request) is not a step of this requirement and must not become
// the start of the next squash.
func TestStepBaseIgnoresDefaultHistory(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, "main")
	w.commitOnBranch("step/s1", w.sess.Branch, map[string]string{"one.txt": "1\n"}, "s1")
	h1 := w.fetchStep("step/s1", "s1")
	if _, err := w.merge("s1", StepRefPrefix+"steps/s1"); err != nil {
		t.Fatal(err)
	}
	w.commitOnBranch("step/s2", "step/s1", map[string]string{"two.txt": "2\n"}, "s2")
	w.fetchStep("step/s2", "s2")

	// The default branch moves with a commit quoting a Step-Head that is an
	// ancestor of s2 but older than the real previous head h1.
	old := w.integLine("rev-parse", h1+"^")
	other := w.otherClone()
	later, err := git.New(git.Config{Home: filepath.Join(t.TempDir(), "home"),
		Clock: clock.NewFake(time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)), // newer than every commit of w.r
		Ident: &git.Identity{Name: "seed", Email: "seed@users.noreply.example"}})
	if err != nil {
		t.Fatal(err)
	}
	must(later.Run(ctx, other, "checkout", "--quiet", "main"))
	writeFiles(t, other, map[string]string{"main.txt": "m\n"})
	must(later.Run(ctx, other, "add", "-A"))
	must(later.Run(ctx, other, "commit", "-q", "-m", "earlier pull request\n\nStep-Head: "+old))
	must(later.Run(ctx, other, "push", "-q", "origin", "HEAD:refs/heads/main"))
	mustErr(t, w.mirror.Update(ctx))
	mustErr(t, w.integ.SyncFromMirror(ctx))
	if _, err := w.integ.SyncBranch(ctx, "r1"); err != nil {
		t.Fatal(err)
	}

	got, err := w.integ.StepBase(ctx, "r1", StepRefPrefix+"steps/s2")
	if err != nil || got != h1 {
		t.Fatalf("StepBase = %q, %v; want the requirement's own previous head %s", got, err, h1)
	}
}
