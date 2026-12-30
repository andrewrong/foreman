package testkit

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// test:testkit-template-copy-is-independent (D-696): a tree is built once per
// key; a copy of a repository works without the template, holds no path into
// it, and copies do not see each other's commits.
func TestTestkitTemplateCopyIsIndependent(t *testing.T) {
	t.Parallel()
	cache := ShortDir(t, "tc")
	builds := 0
	build := func(t testing.TB, root string) {
		builds++
		work := filepath.Join(root, "work")
		WriteFile(t, filepath.Join(work, "a.txt"), "a\n")
		InitRepo(t, work)
		CommitAll(t, work, "seed")
		Git(t, root, "clone", "-q", "--shared", "--", work, filepath.Join(root, "shared"))
		Git(t, work, "worktree", "add", "-q", "--detach", filepath.Join(root, "tree"))
		if err := os.Symlink(filepath.Join(work, "a.txt"), filepath.Join(root, "link")); err != nil {
			t.Fatal(err)
		}
	}
	one, two := ShortDir(t, "fm"), ShortDir(t, "fm")
	CopyTemplate(t, cache, "k", one, build)
	CopyTemplate(t, cache, "k", two, build)
	if builds != 1 {
		t.Fatalf("built %d times", builds)
	}
	CopyTemplate(t, cache, "other", ShortDir(t, "fm"), build)
	if builds != 2 {
		t.Fatalf("another key: built %d times", builds)
	}
	if err := os.RemoveAll(cache); err != nil {
		t.Fatal(err)
	}

	sha := Git(t, filepath.Join(one, "work"), "rev-parse", "HEAD")
	for _, dir := range []string{"work", "shared", "tree"} {
		if got := Git(t, filepath.Join(one, dir), "rev-parse", "HEAD"); got != sha {
			t.Errorf("%s HEAD %s, want %s", dir, got, sha)
		}
		if got := Git(t, filepath.Join(one, dir), "status", "--porcelain"); got != "" {
			t.Errorf("%s is dirty: %q", dir, got)
		}
		Git(t, filepath.Join(one, dir), "fsck", "--connectivity-only")
	}
	for _, f := range []string{"shared/.git/config", "shared/.git/objects/info/alternates", "tree/.git", "work/.git/worktrees/tree/gitdir"} {
		if body := ReadFile(t, filepath.Join(one, f)); strings.Contains(body, filepath.Base(cache)) {
			t.Errorf("%s still names the template: %q", f, body)
		}
	}
	if to, err := os.Readlink(filepath.Join(one, "link")); err != nil || to != filepath.Join(one, "work", "a.txt") {
		t.Errorf("link -> %q, %v", to, err)
	}
	WriteFile(t, filepath.Join(one, "work", "b.txt"), "b\n")
	CommitAll(t, filepath.Join(one, "work"), "only in one")
	if got := Git(t, filepath.Join(two, "work"), "rev-parse", "HEAD"); got != sha {
		t.Errorf("the other copy moved to %s", got)
	}
}

// test:testkit-template-copy-keeps-the-spelling (D-696): a copy made at a path
// that goes through a symlink records that path, not the resolved one, as git
// would have; the product compares the recorded string.
func TestTestkitTemplateCopyKeepsTheSpelling(t *testing.T) {
	t.Parallel()
	plain, err := filepath.EvalSymlinks(t.TempDir()) // the template sits behind no symlink
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(plain, "ln")
	Mkdir(t, filepath.Join(plain, "real"))
	if err := os.Symlink(filepath.Join(plain, "real"), link); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(link, "w")
	CopyTemplate(t, filepath.Join(plain, "cache"), "k", dst, func(t testing.TB, root string) {
		WriteFile(t, filepath.Join(root, "at"), root+"/x\n")
	})
	if got := ReadFile(t, filepath.Join(dst, "at")); got != dst+"/x\n" {
		t.Errorf("recorded %q, want the given spelling %q", got, dst+"/x\n")
	}
}

// test:testkit-git-ceiling-fails-a-passing-run (D-696): RunCounted gives the run
// a fixtures directory, counts the calls of every Counted exec (the fallback
// when none is given) and turns a passing run over the ceiling into a failure.
func TestTestkitGitCeilingFailsAPassingRun(t *testing.T) {
	const env = "FOREMAN_TEST_TESTKIT_FIXTURES"
	t.Setenv(env, "") // restored after the test; RunCounted sets it
	var ran []string
	exec := func(name string) func(context.Context, int) (int, error) {
		return func(_ context.Context, n int) (int, error) {
			ran = append(ran, name)
			return n, nil
		}
	}
	var dir string
	code := 0
	run := func() int {
		dir = os.Getenv(env)
		ran = nil
		Counted(t, env, nil, exec("fallback"))(context.Background(), 1)
		if got, err := Counted(t, env, exec("given"), exec("fallback"))(context.Background(), 7); got != 7 || err != nil {
			t.Errorf("result %d, %v", got, err)
		}
		return code
	}
	if got := RunCounted(env, 2, run); got != 0 || strings.Join(ran, " ") != "fallback given" {
		t.Errorf("at the ceiling: code %d, ran %q", got, ran)
	}
	if got := RunCounted(env, 1, run); got != 1 {
		t.Errorf("over the ceiling: code %d", got)
	}
	code = 2
	if got := RunCounted(env, 1, run); got != 2 {
		t.Errorf("a failed run: code %d", got)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("fixtures directory %s left behind: %v", dir, err)
	}
}

// SeedRemote leaves a bare remote whose main holds one commit of the files.
func TestTestkitSeedRemote(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	run := func(_ context.Context, dir string, args ...string) (string, error) {
		if dir == "" {
			dir = root
		}
		return Git(t, dir, args...), nil
	}
	remote := SeedRemote(t, run, root, map[string]string{"d/a.txt": "a\n"})
	if got := Git(t, remote, "show", "main:d/a.txt"); got != "a" {
		t.Errorf("main holds %q", got)
	}
	if got := Git(t, remote, "log", "--format=%s", "main"); got != "seed" {
		t.Errorf("history %q", got)
	}
}
