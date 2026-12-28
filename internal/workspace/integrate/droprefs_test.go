package integrate

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// put points ref at a new commit on top of from that writes files, made in the
// integration directory itself.
func (w *world) put(ref, from string, files map[string]string) string {
	w.t.Helper()
	ctx := context.Background()
	r := w.r.WithIdentity(integIdent())
	must(r.Run(ctx, w.integ.Path, "checkout", "--quiet", "--force", "--detach", from))
	writeFiles(w.t, w.integ.Path, files)
	must(r.Run(ctx, w.integ.Path, "add", "-A"))
	must(r.Run(ctx, w.integ.Path, "commit", "--quiet", "--allow-empty", "-m", ref))
	must(r.Run(ctx, w.integ.Path, "update-ref", ref, "HEAD"))
	return w.integLine("rev-parse", "HEAD")
}

func (w *world) refs() []string {
	w.t.Helper()
	out := must(w.r.Run(context.Background(), w.integ.Path, "for-each-ref", "--format=%(refname)", "refs/heads/foreman", "refs/foreman", "refs/remotes/origin"))
	return strings.Fields(out)
}

const base = "refs/remotes/mirror/main"

// test:drop-refs-merged-requirement (D-670): every ref of a merged requirement
// goes, those of another requirement (R-p-10 against R-p-1) stay, and the
// directory still works when HEAD was on the deleted branch.
func TestDropRefsMergedRequirement(t *testing.T) {
	w := newWorld(t, "main")
	mine := []string{
		"refs/heads/foreman/R-p-1", "refs/remotes/origin/foreman/R-p-1", "refs/foreman/remote/foreman/R-p-1",
		"refs/foreman/steps/R-p-1/S-1", "refs/foreman/sync/R-p-1", "refs/foreman/head/steps/R-p-1/S-1", "refs/foreman/head/sync/R-p-1",
	}
	other := []string{"refs/heads/foreman/R-p-10", "refs/foreman/steps/R-p-10/S-1", "refs/foreman/sync/R-p-10"}
	for _, ref := range append(slices.Clone(mine), other...) {
		w.put(ref, base, map[string]string{"x.txt": ref})
	}
	must(w.r.Run(context.Background(), w.integ.Path, "checkout", "--quiet", "--force", "foreman/R-p-1"))
	mustErr(t, w.integ.DropRefs(context.Background(), "R-p-1", false, true))
	got := w.refs()
	slices.Sort(got)
	slices.Sort(other)
	if !slices.Equal(got, other) {
		t.Errorf("refs left %v, want only %v", got, other)
	}
	must(w.r.Run(context.Background(), w.integ.Path, "checkout", "--quiet", "--force", "foreman/R-p-10"))
	mustErr(t, w.integ.DropRefs(context.Background(), "R-p-1", false, true)) // nothing left is done
}

// test:drop-refs-cancelled-keeps-unique (D-670): of a cancelled requirement
// only content found nowhere else stays.
func TestDropRefsCancelledKeepsUnique(t *testing.T) {
	w := newWorld(t, "main")
	// R-p-1: the branch holds its own work; step S-1 is in it (squashed, not an
	// ancestor), step S-2 is nowhere else.
	w.put("refs/heads/foreman/R-p-1", base, map[string]string{"one.txt": "1\n"})
	w.put("refs/foreman/steps/R-p-1/S-1", base, map[string]string{"one.txt": "1\n"})
	w.put("refs/foreman/steps/R-p-1/S-2", base, map[string]string{"two.txt": "2\n"})
	w.put("refs/foreman/sync/R-p-1", "refs/heads/foreman/R-p-1~0", map[string]string{})
	// R-p-2: its change reached the target branch as another commit.
	w.put("refs/heads/foreman/R-p-2", base, map[string]string{"done.txt": "d\n"})
	w.put(base, base, map[string]string{"done.txt": "d\n", "later.txt": "l\n"})
	mustErr(t, w.integ.DropRefs(context.Background(), "R-p-1", true, false))
	mustErr(t, w.integ.DropRefs(context.Background(), "R-p-2", true, false))
	got := w.refs()
	want := []string{"refs/foreman/steps/R-p-1/S-2", "refs/heads/foreman/R-p-1"}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("refs left %v, want %v", got, want)
	}
}

// test:drop-refs-cancelled-pushed-pr (D-670): work pushed to a pull request is
// kept by GitHub, so it goes; a step never pushed stays.
func TestDropRefsCancelledPushedPr(t *testing.T) {
	w := newWorld(t, "main")
	tip := w.put("refs/heads/foreman/R-p-1", base, map[string]string{"one.txt": "1\n"})
	must(w.r.Run(context.Background(), w.integ.Path, "update-ref", "refs/remotes/origin/foreman/R-p-1", tip))
	w.put("refs/foreman/steps/R-p-1/S-1", base, map[string]string{"one.txt": "1\n"})
	w.put("refs/foreman/steps/R-p-1/S-2", base, map[string]string{"two.txt": "2\n"})
	mustErr(t, w.integ.DropRefs(context.Background(), "R-p-1", true, true))
	if got := w.refs(); !slices.Equal(got, []string{"refs/foreman/steps/R-p-1/S-2"}) {
		t.Errorf("refs left %v, want only the unpushed step", got)
	}
}

// test:drop-refs-failure-retried (D-670): a delete that fails is reported and a
// later call finishes the job.
func TestDropRefsFailureRetried(t *testing.T) {
	w := newWorld(t, "main")
	w.put("refs/heads/foreman/R-p-1", base, map[string]string{"one.txt": "1\n"})
	w.put("refs/foreman/sync/R-p-1", base, map[string]string{"two.txt": "2\n"})
	lock := filepath.Join(w.integ.Path, ".git", "refs", "foreman", "sync", "R-p-1.lock")
	mustErr(t, os.WriteFile(lock, nil, 0o600))
	if err := w.integ.DropRefs(context.Background(), "R-p-1", false, false); err == nil {
		t.Fatal("a locked ref was reported as removed")
	}
	mustErr(t, os.Remove(lock))
	mustErr(t, w.integ.DropRefs(context.Background(), "R-p-1", false, false))
	if got := w.refs(); len(got) != 0 {
		t.Errorf("refs left %v", got)
	}
}

// test:drop-refs-fetched-session-head (D-670, D-668): what a real fetch from a
// session repo leaves behind, its HEAD ref included, goes with the requirement.
func TestDropRefsFetchedSessionHead(t *testing.T) {
	w := newWorld(t, "main")
	w.commitOnBranch("foreman/r1", "HEAD", map[string]string{"one.txt": "1\n"}, "work")
	w.fetchStep("foreman/r1", "r1/S-1")
	if got := w.refs(); !slices.Contains(got, "refs/foreman/head/steps/r1/S-1") {
		t.Fatalf("the fetch left no HEAD ref: %v", got)
	}
	mustErr(t, w.integ.DropRefs(context.Background(), "r1", false, false))
	if got := w.refs(); len(got) != 0 {
		t.Errorf("refs left %v", got)
	}
}
