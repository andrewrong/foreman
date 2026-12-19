package integrate

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// The exported checkout is a separate repository at the requested commit; the
// integration directory is untouched and bad destinations are refused.
func TestExportCheckout(t *testing.T) {
	w := newWorld(t, "main")
	ctx := context.Background()
	w.commitOnBranch("step/s1", w.sess.Branch, map[string]string{"one.txt": "1\n"}, "s1")
	sha := w.fetchStep("step/s1", "r1/S1")
	headBefore := w.integLine("rev-parse", "HEAD")
	dst := filepath.Join(t.TempDir(), "runs", "r1", "l0")

	mustErr(t, w.integ.ExportCheckout(ctx, sha, dst))
	if got := must(w.r.Line(ctx, dst, "rev-parse", "HEAD")); got != sha {
		t.Fatalf("export HEAD %s, want %s", got, sha)
	}
	if _, err := os.Stat(filepath.Join(dst, "one.txt")); err != nil {
		t.Fatal(err)
	}
	if got := w.integLine("rev-parse", "HEAD"); got != headBefore {
		t.Errorf("integration HEAD moved to %s", got)
	}
	for name, c := range map[string][2]string{
		"existing dst": {sha, dst},
		"inside integ": {sha, filepath.Join(w.integ.Path, "sub")},
		"relative dst": {sha, "l0"},
		"not a sha":    {"refs/heads/main", filepath.Join(t.TempDir(), "x")},
	} {
		if err := w.integ.ExportCheckout(ctx, c[0], c[1]); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// test:export-checkout-base-branch (D-538): a command that diffs against the project's base branch by name works
// in an export: the local base branch sits at merge-base(mirror base, head), so
// the diff shows only the requirement's own changes, even when the mirror base
// has moved on and the integration directory itself is on another branch.
func TestExportCheckoutBaseBranch(t *testing.T) {
	w := newWorld(t, "trunk")
	ctx := context.Background()
	w.commitOnBranch("step/s1", w.sess.Branch, map[string]string{"one.txt": "1\n"}, "s1")
	sha := w.fetchStep("step/s1", "r1/S1")
	mergeBase := w.integLine("rev-parse", "refs/remotes/mirror/trunk")
	// The owner moves the base on after the requirement branched off.
	owner := filepath.Join(t.TempDir(), "owner")
	must(w.r.Run(ctx, "", "clone", "--quiet", w.remote, owner))
	writeFiles(t, owner, map[string]string{"later.txt": "later\n"})
	must(w.r.Run(ctx, owner, "add", "-A"))
	must(w.r.WithIdentity(sessIdent()).Run(ctx, owner, "commit", "-m", "later"))
	must(w.r.Run(ctx, owner, "push", "--quiet", "origin", "HEAD:refs/heads/trunk"))
	mustErr(t, w.mirror.Update(ctx))
	mustErr(t, w.integ.SyncFromMirror(ctx))
	// The integration directory is on a requirement branch, not on the base.
	must(w.r.Run(ctx, w.integ.Path, "checkout", "--quiet", "-B", "foreman/r1", sha))

	for name, export := range map[string]func(context.Context, string, string) error{
		"checkout": w.integ.ExportCheckout, "with base": w.integ.ExportWithBase,
	} {
		dst := filepath.Join(t.TempDir(), "x")
		mustErr(t, export(ctx, sha, dst))
		want := mergeBase
		if name == "with base" { // the PR body check wants the newest base point
			want = w.integLine("rev-parse", "refs/remotes/mirror/trunk")
		}
		if got := must(w.r.Line(ctx, dst, "rev-parse", "trunk")); got != want {
			t.Errorf("%s: trunk is %s, want %s", name, got, want)
		}
		if name != "checkout" {
			continue
		}
		if _, err := w.r.Run(ctx, dst, "diff", "--quiet", "trunk", "--", "later.txt", "a.txt"); err != nil {
			t.Errorf("diff against base over untouched files: %v", err)
		}
		if _, err := w.r.Run(ctx, dst, "diff", "--quiet", "trunk", "--", "one.txt"); err == nil {
			t.Error("diff against base over a touched file passed")
		}
	}
}
