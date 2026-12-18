package rehearse

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
