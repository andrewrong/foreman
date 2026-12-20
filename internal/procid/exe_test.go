package procid

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

// test:procid-executables-resolve-symlinks (D-548): a real child started
// through a relative path inside a symlinked directory is listed with the
// resolved path of its executable, and it stops being listed once it ends.
func TestProcidExecutablesResolveSymlinks(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(base, "releases", "abc")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("releases", "abc"), filepath.Join(base, "current")); err != nil {
		t.Fatal(err)
	}
	pid, stop := testkit.Hold(t, filepath.Join(real, "bin", "foreman"), "./current/bin/foreman", base)

	exe := exeOf(t, pid)
	if want := filepath.Join(real, "bin", "foreman"); exe != want {
		t.Fatalf("pid %d runs %q, want the resolved %q", pid, exe, want)
	}
	stop()
	for _, p := range mustList(t) {
		if p.Pid == pid {
			t.Fatalf("pid %d is still listed after it ended", pid)
		}
	}
}

func mustList(t *testing.T) []Proc {
	t.Helper()
	ps, err := Executables()
	if err != nil {
		t.Fatal(err)
	}
	return ps
}

func exeOf(t *testing.T, pid int) string {
	t.Helper()
	for _, p := range mustList(t) {
		if p.Pid == pid {
			return p.Exe
		}
	}
	t.Fatalf("pid %d is not listed", pid)
	return ""
}
