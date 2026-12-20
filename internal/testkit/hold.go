package testkit

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

const holdEnv = "TESTKIT_HOLD_PROCESS"

// A copy of a test binary started by Hold sees holdEnv in its environment and
// does nothing but wait for its stdin to close, whatever package it came from.
func init() {
	if os.Getenv(holdEnv) != "" {
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
}

// Hold starts a real process whose executable is a copy of the running test
// binary placed at dst (a copy of a platform binary such as sleep is killed
// by macOS, a Go binary is not). run is how the process is started: dst, a
// path to it through a symlink, or a path relative to dir. The process lives
// until the test ends or the returned stop is called; it returns the pid.
func Hold(t testing.TB, dst, run, dir string) (pid int, stop func()) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeExecutable(dst, src); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(run)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), holdEnv+"=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop = func() { _ = in.Close(); _ = cmd.Wait() }
	t.Cleanup(stop)
	return cmd.Process.Pid, stop
}

// writeExecutable writes dst with no fork running, because a child forked while
// the write descriptor is open inherits it and exec of dst then fails "text file
// busy" (golang/go#22315).
func writeExecutable(dst string, body []byte) error {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	return os.WriteFile(dst, body, 0o755)
}
