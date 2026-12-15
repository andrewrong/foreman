package launch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

func TestEnsureShortTmpShapeAndReuse(t *testing.T) {
	runDir := "/h1/runs/t9z8y7x6" // the run directory need not exist; 8-byte run id, unlikely to meet a real Run
	root, err := ShortTmpRoot()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := EnsureShortTmp("t9z8y7x6", runDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if filepath.Dir(dir) != root || len(dir) > policy.MaxShortTmpLen {
		t.Errorf("dir %q (%d bytes) not directly under %q within %d bytes", dir, len(dir), root, policy.MaxShortTmpLen)
	}
	if id, tag, ok := ParseShortTmp(filepath.Base(dir)); !ok || id != "t9z8y7x6" || tag != ShortTmpTag(runDir) {
		t.Errorf("ParseShortTmp(%q) = %q, %q, %v", filepath.Base(dir), id, tag, ok)
	}
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v err %v, want a 0700 directory", fi, err)
	}
	again, err := EnsureShortTmp("t9z8y7x6", runDir)
	if err != nil || again != dir {
		t.Errorf("second Ensure = %q, %v; want the same %q", again, err, dir)
	}
}

// The same run id under two FOREMAN_HOMEs (or two parallel tests) must not
// share a directory.
func TestShortTmpDiffersPerHome(t *testing.T) {
	a, err := ShortTmpPath("r1", "/h1/runs/r1")
	if err != nil {
		t.Fatal(err)
	}
	b, err := ShortTmpPath("r1", "/h2/runs/r1")
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Errorf("both homes got %s", a)
	}
}

func TestShortTmpPathRejectsBadRunIDs(t *testing.T) {
	for _, id := range []string{"", ".", "..", "a/b", strings.Repeat("r", 20)} {
		if p, err := ShortTmpPath(id, "/h/runs/x"); err == nil {
			t.Errorf("run id %q accepted as %s", id, p)
		}
	}
}

func TestParseShortTmp(t *testing.T) {
	for name, want := range map[string]string{"fm-r1-0a1b2c": "r1", "fm-a-b-ffffff": "a-b"} {
		if id, _, ok := ParseShortTmp(name); !ok || id != want {
			t.Errorf("ParseShortTmp(%q) = %q, %v; want %q", name, id, ok, want)
		}
	}
	for _, name := range []string{"fm-r1", "fm--0a1b2c", "xx-r1-0a1b2c", "fm-r1-0a1b2", "fm-r1-0a1b2g"} {
		if id, _, ok := ParseShortTmp(name); ok {
			t.Errorf("ParseShortTmp(%q) = %q, want no match", name, id)
		}
	}
}
