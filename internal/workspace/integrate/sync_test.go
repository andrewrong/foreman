package integrate

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// test:base-merged-into-step-head (D-154): a step head cut before main moved
// gets main merged in without touching the session repo; the session head is
// the first parent and the merged tree has both sides' files.
func TestBaseMergedIntoStepHead(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, "main")
	w.commitOnBranch("foreman/r1", "main", map[string]string{"step.txt": "step\n"}, "step work")
	head := w.fetchStep("foreman/r1", "S1")
	if got, err := w.integ.MergeBaseInto(ctx, head, "step S1"); err != nil || got != head {
		t.Fatalf("up to date head: got %s, %v; want it unchanged", got, err)
	}
	w.moveMain(w.otherClone(), map[string]string{"mise.toml": "[tools]\npnpm = \"9\"\n"})
	merged, err := w.integ.MergeBaseInto(ctx, head, "step S1")
	if err != nil || merged == head {
		t.Fatalf("MergeBaseInto = %s, %v; want a new merge commit", merged, err)
	}
	if first := w.integLine("rev-parse", merged+"^1"); first != head {
		t.Errorf("first parent %s, want the step head %s", first, head)
	}
	files := strings.Fields(w.integLine("ls-tree", "-r", "--name-only", merged))
	for _, want := range []string{"step.txt", "mise.toml", "a.txt"} {
		if !slices.Contains(files, want) {
			t.Errorf("merged tree lacks %s: %v", want, files)
		}
	}
	if behind, err := w.integ.BehindBase(ctx, merged); err != nil || behind {
		t.Errorf("merged head still behind main: %v, %v", behind, err)
	}
	if got := w.integLine("rev-parse", "refs/foreman/steps/S1"); got != head {
		t.Errorf("the step ref moved to %s: the session head must stay as the coder left it", got)
	}
}

// test:base-conflict-names-files (D-154): a real content conflict creates
// nothing and names the conflicting files.
func TestBaseConflictNamesFiles(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, "main")
	w.commitOnBranch("foreman/r1", "main", map[string]string{"a.txt": "step version\n"}, "step edits a")
	head := w.fetchStep("foreman/r1", "S1")
	w.moveMain(w.otherClone(), map[string]string{"a.txt": "main version\n"})
	_, err := w.integ.MergeBaseInto(ctx, head, "step S1")
	var ce *ConflictError
	if !errors.As(err, &ce) || !slices.Equal(ce.Files, []string{"a.txt"}) {
		t.Fatalf("err = %v; want a ConflictError for a.txt", err)
	}
}

// test:requirement-branch-merges-main (D-154): SyncBranch merges main into
// the requirement branch as a fast-forward of the branch, also after the
// branch was pushed, and never rewrites what is published.
func TestRequirementBranchMergesMain(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, "main")
	readyToPush(t, w)
	mustErr(t, w.integ.Push(ctx, "r1"))
	published := w.integLine("rev-parse", "refs/heads/foreman/r1")
	w.moveMain(w.otherClone(), map[string]string{"x.txt": "x\n"})
	tip, err := w.integ.SyncBranch(ctx, "r1")
	if err != nil || tip == published {
		t.Fatalf("SyncBranch = %s, %v; want a merge commit on top of the published head", tip, err)
	}
	if _, err := w.r.Run(ctx, w.integ.Path, "merge-base", "--is-ancestor", published, tip); err != nil {
		t.Errorf("the published head is not an ancestor of the new tip: %v", err)
	}
	mustErr(t, w.integ.Push(ctx, "r1")) // a plain push: it is a fast-forward
	if again, err := w.integ.SyncBranch(ctx, "r1"); err != nil || again != tip {
		t.Errorf("second SyncBranch = %s, %v; want %s unchanged", again, err, tip)
	}
}

// test:merged-head-covers-ours (D-196): a head a person merged counts as ours when it equals or
// contains the step head (a commit made on top of it); an unrelated commit does not, and a commit
// the object store does not have is "not shown", never a pass.
func TestMergedHeadCoversOurs(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, "main")
	w.commitOnBranch("foreman/r1", "main", map[string]string{"step.txt": "step\n"}, "step work")
	head := w.fetchStep("foreman/r1", "S1")
	w.moveMain(w.otherClone(), map[string]string{"mise.toml": "[tools]\npnpm = \"9\"\n"})
	over, err := w.integ.MergeBaseInto(ctx, head, "step S1")
	if err != nil || over == head {
		t.Fatalf("MergeBaseInto = %s, %v", over, err)
	}
	main := w.integLine("rev-parse", "refs/remotes/mirror/main")
	for name, tc := range map[string]struct {
		merged string
		want   bool
	}{
		"equal":                    {head, true},
		"contains our head":        {over, true},
		"unrelated default branch": {main, false},
		"unknown object":           {strings.Repeat("ab", 20), false},
	} {
		if got := w.integ.MergedCoversOurs(ctx, "", head, tc.merged); got != tc.want {
			t.Errorf("%s: covers = %v, want %v", name, got, tc.want)
		}
	}
}
