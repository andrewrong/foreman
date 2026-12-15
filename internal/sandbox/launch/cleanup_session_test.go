package launch

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

const treeSpawn = `set -m
/bin/sh -c '(TMPDIR=/fm-changed FM_TEST_BLOCK=hold "$0" </dev/null &)' "$FM_BIN"
echo leader`

// startOtherSession starts a process of an unrelated session of this user, the
// stand-in for everything a sweep must not touch.
func startOtherSession(t *testing.T) *exec.Cmd {
	t.Helper()
	other := exec.Command(os.Args[0])
	other.Env = []string{"FM_TEST_BLOCK=hold"}
	other.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, err := other.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill() })
	if _, err := bufio.NewReader(out).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	return other
}

// stillAlive ends the process with SIGUSR1, which it exits 0 on, and so proves
// it was alive until now.
func stillAlive(t *testing.T, other *exec.Cmd) {
	t.Helper()
	if err := other.Process.Signal(syscall.SIGUSR1); err != nil {
		t.Fatal(err)
	}
	if err := other.Wait(); err != nil {
		t.Errorf("the process of another session was killed: %v", err)
	}
}

// test:cleanup-end-reaps-session-descendants (D-442): an L0 command (through
// Launcher.Run and its Cleanup) leaves a double-forked process in a new group
// with another TMPDIR; End terminates it, and leaves another session alone.
func TestCleanupEndReapsSessionDescendants(t *testing.T) {
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	other := startOtherSession(t)
	fake := clock.NewFake(time.Unix(1_000_000, 0))
	l := Launcher{PassThrough: true, Clock: fake}
	pol := newPolicy(t)
	cl := l.BeginCleanup(pol)
	exit, err := l.Run(context.Background(), pol, []string{"/bin/sh", "-c", treeSpawn},
		IO{Stdout: pw, ExtraEnv: map[string]string{"FM_BIN": os.Args[0]}, Cleanup: cl})
	_ = pw.Close()
	if err != nil || exit.Code != 0 {
		t.Fatalf("command = %+v, %v", exit, err)
	}
	var orphan int
	sc := bufio.NewScanner(pr)
	for orphan == 0 && sc.Scan() {
		if f := strings.Fields(sc.Text()); len(f) == 2 && f[0] == "hold" {
			orphan, _ = strconv.Atoi(f[1])
		}
	}
	if orphan == 0 {
		t.Fatal("the command left no process behind")
	}
	t.Cleanup(func() { _ = syscall.Kill(orphan, syscall.SIGKILL) })
	done := make(chan string, 1)
	go func() { done <- cl.End() }()
	var line string
	for ended := false; !ended; {
		select {
		case line = <-done:
			ended = true
		default:
			fake.AdvanceToNext(time.Hour)
		}
	}
	if !strings.Contains(line, "terminated 1 stray") {
		t.Errorf("cleanup line = %q, want one stray terminated", line)
	}
	if !awaitEOF(t, pr) {
		t.Fatal("the double-forked descendant survived the command's cleanup")
	}
	stillAlive(t, other)
}

// awaitEOF returns once every writer of r is gone: the orphan has actually died
// (a zombie holds no descriptors).
func awaitEOF(t *testing.T, r io.Reader) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second) // hang-guard
	defer cancel()
	done := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, r); close(done) }()
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
	}
}
