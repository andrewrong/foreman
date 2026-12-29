package launch

import (
	"os"
	"path/filepath"
	"testing"
)

// The GOCACHEPROG helper of a running session is the release it started with,
// not whatever the "current" link points at after a switch (D-680).
func TestGoCacheProgResolvesReleaseLink(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "releases", "aaa", "foreman")
	if err := os.MkdirAll(filepath.Dir(bin), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("releases", "aaa"), filepath.Join(root, "current")); err != nil {
		t.Fatal(err)
	}
	if got := (Launcher{GoCacheProg: filepath.Join(root, "current", "foreman")}).progExe(); got != bin {
		t.Errorf("progExe = %q, want %q", got, bin)
	}
}
