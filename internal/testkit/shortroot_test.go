package testkit

import (
	"path/filepath"
	"strings"
	"testing"
)

// test:testkit-short-dir-root (D-514): ShortDir and TinyDir make their
// directories under FOREMAN_TMP_ROOT when it is set, so a test run from a
// requirement window writes to the RAM disk and not to the internal SSD.
func TestTestkitShortDirRoot(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FOREMAN_TMP_ROOT", root)
	for name, d := range map[string]string{"ShortDir": ShortDir(t, "sd"), "TinyDir": TinyDir(t)} {
		if filepath.Dir(d) != root {
			t.Errorf("%s = %q, want a directory directly under %q", name, d, root)
		}
	}
	t.Setenv("FOREMAN_TMP_ROOT", "")
	if d := ShortDir(t, "sd"); !strings.HasPrefix(d, "/tmp/") {
		t.Errorf("without a root ShortDir = %q, want it under /tmp", d)
	}
}
