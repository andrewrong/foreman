package testkit

import (
	"fmt"
	"os"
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
	t.Setenv("RAM_ROOT", "")
	if d := ShortDir(t, "sd"); !strings.HasPrefix(d, "/tmp/") {
		t.Errorf("without a root ShortDir = %q, want it under /tmp", d)
	}
}

// test:testkit-short-root (D-529): ShortRoot is the one directory tests that
// call os.MkdirTemp themselves use: FOREMAN_TMP_ROOT, else a mounted short
// RAM_ROOT, else /tmp.
func TestTestkitShortRoot(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FOREMAN_TMP_ROOT", root)
	if got := ShortRoot(); got != root {
		t.Errorf("ShortRoot() = %q, want FOREMAN_TMP_ROOT %q", got, root)
	}
	short := mkShort(t)
	t.Setenv("FOREMAN_TMP_ROOT", "")
	t.Setenv("RAM_ROOT", short)
	if got := ShortRoot(); got != short {
		t.Errorf("ShortRoot() = %q, want RAM_ROOT %q", got, short)
	}
	t.Setenv("RAM_ROOT", short+"/unmounted")
	if got := ShortRoot(); got != "/tmp" {
		t.Errorf("unmounted RAM_ROOT: ShortRoot() = %q, want /tmp", got)
	}
}

// mkShort makes a short existing directory outside any configured root.
func mkShort(t *testing.T) string {
	t.Helper()
	d := fmt.Sprintf("/tmp/rr%d", os.Getpid())
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}
