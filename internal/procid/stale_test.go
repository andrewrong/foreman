package procid

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/testkit"
)

func staleOf(t *testing.T, name, installed string, pid int) (Stale, bool) {
	t.Helper()
	ss, err := staleAt(name, installed)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range ss {
		if s.Pid == pid {
			return s, true
		}
	}
	return Stale{}, false
}

// test:procid-stale-executables (D-574): a real process named herdr is not
// stale while its file is as it was; it is once the file is replaced after the
// process started, and a process of another name is never reported.
func TestProcidStaleExecutables(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "herdr")
	pid, _ := testkit.Hold(t, exe, exe, dir)
	other, _ := testkit.Hold(t, filepath.Join(dir, "other"), filepath.Join(dir, "other"), dir)
	if _, ok := staleOf(t, "herdr", exe, pid); ok {
		t.Fatalf("pid %d is reported stale before its file changed", pid)
	}
	later := time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC) // after any process started
	for _, f := range []string{exe, filepath.Join(dir, "other")} {
		if err := os.Chtimes(f, later, later); err != nil {
			t.Fatal(err)
		}
	}
	s, ok := staleOf(t, "herdr", exe, pid)
	if !ok || s.Exe != exe || s.Gone || s.ModTime.IsZero() {
		t.Fatalf("pid %d after its file was replaced: %+v listed=%v", pid, s, ok)
	}
	if _, ok := staleOf(t, "herdr", exe, other); ok {
		t.Fatalf("pid %d runs another program and must not be reported", other)
	}
}

// test:procid-stale-executables-deleted (D-574): a process whose file was
// deleted is reported as gone.
func TestProcidStaleExecutablesDeleted(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "herdr")
	pid, _ := testkit.Hold(t, exe, exe, dir)
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	if s, ok := staleOf(t, "herdr", exe, pid); !ok || !s.Gone {
		t.Fatalf("pid %d after its file was deleted: %+v listed=%v", pid, s, ok)
	}
}

// test:stale-exe-ignores-same-name-elsewhere (D-597): a process called herdr
// whose file lies outside the installed herdr's path is not that program, even
// when its file is newer than the process.
func TestStaleExeIgnoresSameNameElsewhere(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(dir, "bin", "herdr")
	if err := os.MkdirAll(filepath.Dir(installed), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(installed, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(dir, "fake", "herdr")
	pid, _ := testkit.Hold(t, fake, fake, dir)
	later := time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(fake, later, later); err != nil {
		t.Fatal(err)
	}
	if s, ok := staleOf(t, "herdr", installed, pid); ok {
		t.Fatalf("pid %d runs a herdr outside the installed path and must not be reported: %+v", pid, s)
	}
}
