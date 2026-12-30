package verify_test

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/andrewrong/foreman/internal/ops"
	"github.com/andrewrong/foreman/internal/testkit"
)

// A submodule with "ignore = all" moves unseen neither by verify's change list
// and tree state, nor by the commit hook, nor by the status a worktree sweep
// reads; a moved file is listed under both names (D-701).
func TestVerifySeesThroughRepositorySettings(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	files := fxFiles()
	files[".gitmodules"] = "[submodule \"sub\"]\n\tpath = sub\n\turl = ./sub\n\tignore = all\n"
	dir := fxRepo(t, files)
	sub := filepath.Join(dir, "sub")
	testkit.Mkdir(t, sub)
	testkit.InitRepo(t, sub)
	testkit.Git(t, sub, "commit", "-q", "--allow-empty", "-m", "one")
	testkit.Git(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+testkit.Git(t, sub, "rev-parse", "HEAD")+",sub")
	testkit.Git(t, dir, "commit", "-q", "-m", "link")
	base := testkit.Git(t, dir, "rev-parse", "HEAD")
	if code, out := runVerifyCmd(t, dir); code != 0 {
		t.Fatalf("verify = %d\n%s", code, out)
	}
	if code, out := hookCode(t, dir, "git commit -a -m x"); code != 0 {
		t.Fatalf("hook after verify = %d\n%s", code, out)
	}
	testkit.Git(t, sub, "commit", "-q", "--allow-empty", "-m", "two")
	if code, out := hookCode(t, dir, "git commit -a -m x"); code == 0 {
		t.Errorf("the hook let a moved submodule pointer through:\n%s", out)
	}
	if status, err := ops.Git(ctx, dir, nil, "status", "--porcelain"); err != nil || status == "" {
		t.Errorf("status = %q, %v; want the submodule listed", status, err)
	}
	testkit.Git(t, dir, "mv", "c/c.go", "c/d.go")
	repo, err := ops.Locate(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := repo.ChangedFiles(ctx, base)
	if slices.Sort(got); err != nil || !slices.Equal(got, []string{"c/c.go", "c/d.go", "sub"}) {
		t.Errorf("ChangedFiles = %q, %v", got, err)
	}
}
