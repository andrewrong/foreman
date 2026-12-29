package scripted

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/harness/api"
)

// envHost makes the test binary play a test process that owns a session.
const envHost = "FOREMAN_SCRIPTED_TEST_HOST"

// runHost starts the scripted child of dir the way a session is started (its
// own session, an inherited slot file on fd 3) and lives until it is killed or
// its stdin ends.
func runHost(dir string) int {
	a, err := New(testLeaseValue(), Config{Script: filepath.Join(dir, "script.json")})
	if err != nil {
		fmt.Fprintln(os.Stderr, "host:", err)
		return 1
	}
	inv, err := a.BuildInvocation(api.RunSpec{Role: api.RoleCoder, RunID: "r", RunDir: dir, MaxTurns: 1, Timeout: time.Hour})
	if err != nil {
		fmt.Fprintln(os.Stderr, "host:", err)
		return 1
	}
	cmd := exec.Command(inv.Argv[0], inv.Argv[1:]...)
	for k, v := range inv.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.ExtraFiles = []*os.File{os.NewFile(3, "slot")}
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() != nil {
		return 1
	}
	fmt.Println(cmd.Process.Pid) // for the test's killAtTestEnd
	_, _ = io.Copy(io.Discard, os.Stdin)
	return 0
}

// killAtTestEnd kills the session led by pid when the test ends, however it
// ends: a guard waits for the end of its stdin, which t.Cleanup closes and the
// kernel closes when the test process dies (a -timeout panic runs no cleanup).
// Without it a failing run leaves the child holding its CPU slot.
func killAtTestEnd(t *testing.T, pid int) {
	t.Helper()
	guard := exec.Command("/bin/sh", "-c", `read _; kill -KILL "-$1" 2>/dev/null`, "sh", strconv.Itoa(pid))
	in, err := guard.StdinPipe()
	if err == nil {
		err = guard.Start()
	}
	if err != nil {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		t.Fatal(err)
	}
	t.Cleanup(func() {
		in.Close()
		_ = guard.Wait() // its status is the kill's: 1 when the child is gone already
	})
}

// TestScriptedChildEndsWithItsTestProcess: a test process that is killed while
// its scripted session is held at a Block action takes the session with it, so
// the CPU slot the session inherited is free again (D-604).
func TestScriptedChildEndsWithItsTestProcess(t *testing.T) {
	dir := t.TempDir()
	fifo, slot := filepath.Join(dir, "gate"), filepath.Join(dir, "slot")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	script := `{"actions":[{"block":"` + fifo + `"}]}`
	if err := os.WriteFile(filepath.Join(dir, "script.json"), []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	held, err := os.OpenFile(slot, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	host := exec.Command(os.Args[0])
	host.Env = append(os.Environ(), envHost+"="+dir)
	host.ExtraFiles = []*os.File{held}
	host.Stderr = os.Stderr
	if _, err := host.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	out, err := host.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := host.Start(); err != nil {
		t.Fatal(err)
	}
	var child int
	if _, err := fmt.Fscan(out, &child); err != nil {
		t.Fatal(err)
	}
	killAtTestEnd(t, child)
	held.Close()                                // host and child keep the lock
	w, err := os.OpenFile(fifo, os.O_WRONLY, 0) // returns once the child is at Block
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close() // nothing is ever written: only the host's death ends the child
	if err := host.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = host.Wait()
	free, err := os.OpenFile(slot, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer free.Close()
	if err := syscall.Flock(int(free.Fd()), syscall.LOCK_EX); err != nil { // returns when every holder exited
		t.Fatal(err)
	}
}
