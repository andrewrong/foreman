package rehearse

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/shorttmp"
)

// test:git-checkout-tmp-root (D-529): the clean checkout of a draft check or a
// rehearsal (node_modules, .git: gigabytes a day) is made under the configured
// tmp_root, so it lands on the RAM disk; with the root unset or not mounted
// the process's own temp dir is used and nothing fails.
func TestGitCheckoutTmpRoot(t *testing.T) {
	repo := gitRepo(t, map[string]string{"ok.txt": "fine\n"})
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("RAM_ROOT", "")
	t.Setenv("FOREMAN_TMP_ROOT", root)
	dir := checkoutOf(t, repo)
	if filepath.Dir(dir) != root || !strings.HasPrefix(filepath.Base(dir), "foreman-checkout-") {
		t.Errorf("checkout %q, want foreman-checkout-* directly under tmp_root %q", dir, root)
	}
	if _, err := os.Stat(filepath.Join(dir, "ok.txt")); err != nil {
		t.Errorf("checkout lacks the file: %v", err)
	}

	t.Setenv("FOREMAN_TMP_ROOT", filepath.Join(root, "unmounted"))
	other := checkoutOf(t, repo)
	if strings.HasPrefix(other, root) {
		t.Errorf("unmounted root: checkout %q is under %q", other, root)
	}
}

// test:git-checkout-removes-read-only-tree (D-601): the checkout of a project
// that builds a read-only Go module tree inside it is removed completely by
// the returned cleanup.
func TestGitCheckoutRemovesReadOnlyTree(t *testing.T) {
	repo := gitRepo(t, map[string]string{"ok.txt": "fine\n"})
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("RAM_ROOT", "")
	t.Setenv("FOREMAN_TMP_ROOT", root)
	dir, cleanup, err := GitCheckout(context.Background(), []string{repo}, "main")
	if err != nil {
		t.Fatal(err)
	}
	mod := filepath.Join(dir, "mod", "x")
	if err := os.MkdirAll(mod, 0o700); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(mod, "f")
	if err := os.WriteFile(f, []byte("v"), 0o400); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{mod, filepath.Dir(mod)} {
		if err := os.Chmod(d, 0o500); err != nil {
			t.Fatal(err)
		}
	}
	cleanup()
	if left, _ := os.ReadDir(root); len(left) != 0 {
		t.Errorf("checkout left behind: %v", left)
		_ = shorttmp.RemoveAll(dir)
	}
}

// test:git-checkout-held (D-629): the checkout is held until its cleanup, so no
// sweep takes it between two long commands of a rehearsal.
func TestGitCheckoutHeld(t *testing.T) {
	repo := gitRepo(t, map[string]string{"ok.txt": "fine\n"})
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("RAM_ROOT", "")
	t.Setenv("FOREMAN_TMP_ROOT", root)
	dir, cleanup, err := GitCheckout(context.Background(), []string{repo}, "main")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	removed, err := shorttmp.Sweep(root, time.Time{}, func(shorttmp.Entry) shorttmp.Verdict { return shorttmp.Reap })
	if err != nil || len(removed) > 0 {
		t.Errorf("swept a checkout in use (%s): %v, %v", dir, removed, err)
	}
}
