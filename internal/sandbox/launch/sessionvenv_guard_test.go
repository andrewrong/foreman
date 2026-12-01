package launch

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// foreignVenv plants a .venv in a new project that links into the farms of the
// run dirs owners (which do not exist unless the caller made them).
func (s *sessionVenvEnv) foreignVenv(t *testing.T, name string, owners ...string) string {
	t.Helper()
	d := s.project(t, name)
	targets := make([]string, 0, len(owners))
	for _, o := range owners {
		targets = append(targets, farmLink(o))
	}
	venv(t, d, targets...)
	return d
}

// TestSessionVenvOwnerPidFileNotRegularIsUnjudgeable: the run dir a link names
// comes from the checkout, which a session controls. A pid.json that is a FIFO
// (reading it would block foremand), a link, or larger than a pid file cannot be
// judged: the .venv stays and the Run clones. A missing pid.json means not in use.
func TestSessionVenvOwnerPidFileNotRegularIsUnjudgeable(t *testing.T) {
	t.Parallel()
	s := newSessionVenvEnv(t)
	owner := filepath.Join(s.root, "run-forged")
	d := s.foreignVenv(t, "forged", owner)
	pid := filepath.Join(owner, PidFileName)
	if err := os.MkdirAll(owner, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(pid, 0o600); err != nil {
		t.Skipf("no fifo: %v", err)
	}
	pol, mode := s.run(t, false) // a blocking read would hang here until go test -timeout
	mustLinked(t, mode, pol, false)
	if !exists(filepath.Join(d, ".venv")) {
		t.Fatal("the .venv behind a FIFO pid.json was removed")
	}
	_ = os.Remove(pid)
	if err := os.Symlink("/dev/zero", pid); err != nil {
		t.Fatal(err)
	}
	pol, mode = s.run(t, false)
	mustLinked(t, mode, pol, false)
	if !exists(filepath.Join(d, ".venv")) {
		t.Fatal("the .venv behind a pid.json link was removed")
	}
	_ = os.Remove(pid)
	plant(t, owner, map[string]string{PidFileName: strings.Repeat("x", 1<<20)})
	pol, mode = s.run(t, false)
	mustLinked(t, mode, pol, false)
	if !exists(filepath.Join(d, ".venv")) {
		t.Fatal("the .venv behind an oversized pid.json was removed")
	}
	_ = os.Remove(pid)
	pol, mode = s.run(t, false)
	mustLinked(t, mode, pol, true)
	if exists(filepath.Join(d, ".venv")) {
		t.Error("with no pid.json the owner is not in use: the .venv must be removed")
	}
}

// TestSessionVenvTooManyOwnersIsUnjudgeable: every owner costs a ps; a .venv
// naming more than venvOwnerLimit run dirs is not judged.
func TestSessionVenvTooManyOwnersIsUnjudgeable(t *testing.T) {
	t.Parallel()
	s := newSessionVenvEnv(t)
	var owners []string
	for i := range 17 {
		owners = append(owners, filepath.Join(s.root, fmt.Sprintf("run-g%d", i)))
	}
	d := s.foreignVenv(t, "many", owners...)
	pol, mode := s.run(t, false)
	mustLinked(t, mode, pol, false)
	if !exists(filepath.Join(d, ".venv")) {
		t.Error("the .venv with too many owners was removed")
	}
}

// chmodBack changes the mode of dir for the test and restores it afterwards;
// it skips when the process is root (permissions do not bind it).
func chmodBack(t *testing.T, dir string, mode os.FileMode) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root is not bound by permissions")
	}
	if err := os.Chmod(dir, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
}

// TestSessionVenvUnreadableLibFallsBackToClone: a .venv whose lib directory
// cannot be read cannot be judged; it is not taken for one without farm links.
func TestSessionVenvUnreadableLibFallsBackToClone(t *testing.T) {
	t.Parallel()
	s := newSessionVenvEnv(t)
	d := s.foreignVenv(t, "nolib", filepath.Join(s.root, "run-gone"))
	chmodBack(t, filepath.Join(d, ".venv", "lib"), 0)
	pol, mode := s.run(t, false)
	mustLinked(t, mode, pol, false)
}

// TestSessionVenvStatErrorFallsBackToClone: a directory whose entries cannot be
// examined (listable but not searchable) is not taken for a non-project; and a
// checkout that cannot be opened is not ready.
func TestSessionVenvStatErrorFallsBackToClone(t *testing.T) {
	t.Parallel()
	s := newSessionVenvEnv(t)
	d := s.project(t, "locked")
	chmodBack(t, d, 0o600)
	pol, mode := s.run(t, false)
	mustLinked(t, mode, pol, false)
	plant(t, s.root, map[string]string{"afile": "x"})
	if sessionVenvsReady(filepath.Join(s.root, "afile")) {
		t.Error("a checkout that is not a directory must not be ready")
	}
	if !sessionVenvsReady(filepath.Join(s.root, "absent")) {
		t.Error("a checkout that does not exist has nothing to protect")
	}
}
