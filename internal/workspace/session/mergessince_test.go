package session

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// TestMergesSinceCountsMergesAfterTheLastDocCommit makes a real history: merge
// commits before and after the newest commit that touches the document and
// a plain commit, which is not counted.
func TestMergesSinceCountsMergesAfterTheLastDocCommit(t *testing.T) {
	ctx := context.Background()
	r := newRunner(t)
	remote := seedRemote(t, r)
	work := filepath.Join(t.TempDir(), "w")
	must(r.Run(ctx, "", "clone", remote, work))
	n := 0
	write := func(name string) {
		n++
		mustErr(t, os.MkdirAll(filepath.Dir(filepath.Join(work, name)), 0o700))
		mustErr(t, os.WriteFile(filepath.Join(work, name), []byte(name+strconv.Itoa(n)), 0o600))
		must(r.Run(ctx, work, "add", "-A"))
		must(r.Run(ctx, work, "commit", "-m", "change "+name))
	}
	merge := func(branch string) {
		must(r.Run(ctx, work, "checkout", "-b", branch))
		write(branch + ".txt")
		must(r.Run(ctx, work, "checkout", "main"))
		must(r.Run(ctx, work, "merge", "--no-ff", "-m", "merge "+branch, branch))
	}
	merge("t1")
	write("docs/plan.md")
	merge("t2")
	merge("t3")
	write("other.txt") // a plain commit is not a merge
	must(r.Run(ctx, work, "push", "origin", "HEAD:refs/heads/main"))
	m, err := CloneMirror(ctx, r, filepath.Join(t.TempDir(), "mirror.git"), remote)
	mustErr(t, err)

	if n, err := m.MergesSince(ctx, "main", "docs/plan.md"); err != nil || n != 2 {
		t.Fatalf("merges since plan.md = %d, %v; want 2", n, err)
	}
	if n, err := m.MergesSince(ctx, "main", "never-existed.md"); err != nil || n != 3 {
		t.Fatalf("merges since a path never touched = %d, %v; want all 3", n, err)
	}
	write("docs/plan.md")
	must(r.Run(ctx, work, "push", "origin", "HEAD:refs/heads/main"))
	mustErr(t, m.Update(ctx))
	if n, err := m.MergesSince(ctx, "main", "docs/plan.md"); err != nil || n != 0 {
		t.Fatalf("merges since plan.md after rewriting it = %d, %v; want 0", n, err)
	}
	if _, err := m.MergesSince(ctx, "no-such-branch", "docs/plan.md"); err == nil {
		t.Fatal("missing branch accepted")
	}
}
