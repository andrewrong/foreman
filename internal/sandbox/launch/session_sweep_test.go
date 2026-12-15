package launch

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"

	"golang.org/x/sys/unix"
)

// holdTree is the incident's shape (D-442): a Setsid session leader whose shell
// runs a child in a NEW process group (job control, as an agent CLI's Bash tool
// does), which double-forks a long-lived process with its TMPDIR changed.
type holdTree struct {
	leader *exec.Cmd
	orphan int // the double-forked process
	gone   chan struct{}
	out    *os.File // read end of the pipe the orphan (and leader) write to
}

const treeSpawn = `set -m
/bin/sh -c '(TMPDIR=/fm-changed FM_TEST_BLOCK=hold "$0" </dev/null &)' "$FM_BIN"
echo leader`

const treeScript = treeSpawn + "\nread x"

func startHoldTree(t *testing.T) holdTree {
	t.Helper()
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pr.Close() })
	leader := exec.Command("/bin/sh", "-c", treeScript)
	leader.Env = []string{"PATH=/bin:/usr/bin", "FM_BIN=" + os.Args[0]}
	leader.Stdout = pw
	leader.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if _, err := leader.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	if err := leader.Start(); err != nil {
		t.Fatal(err)
	}
	_ = pw.Close()
	gone := make(chan struct{})
	go func() { _ = leader.Wait(); close(gone) }()
	t.Cleanup(func() { _ = leader.Process.Kill() })
	tr := holdTree{leader: leader, out: pr, gone: gone}
	sc := bufio.NewScanner(pr)
	for sawLeader := false; tr.orphan == 0 || !sawLeader; {
		if !sc.Scan() {
			t.Fatalf("tree did not come up: %v", sc.Err())
		}
		sawLeader = sawLeader || sc.Text() == "leader"
		if f := strings.Fields(sc.Text()); len(f) == 2 && f[0] == "hold" {
			tr.orphan, _ = strconv.Atoi(f[1])
		}
	}
	t.Cleanup(func() { _ = syscall.Kill(tr.orphan, syscall.SIGKILL) })
	// The premise of the incident: same session, other group, other TMPDIR.
	lead := leader.Process.Pid
	if sid, _ := unix.Getsid(tr.orphan); sid != lead {
		t.Fatalf("orphan sid = %d, want the leader %d", sid, lead)
	}
	if pg, _ := syscall.Getpgid(tr.orphan); pg == lead {
		t.Fatalf("orphan is in the leader's group %d; the fixture did not make a new group", pg)
	}
	return tr
}

// awaitEOF returns once every writer of the tree's pipe is gone, that is the
// orphan has actually died (a zombie holds no descriptors).
func (tr holdTree) awaitEOF(t *testing.T) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second) // hang-guard
	defer cancel()
	done := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, tr.out); close(done) }()
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
	}
}

func writePid(t *testing.T, runDir string, pid int) {
	t.Helper()
	start, _, ok := ProcInfo(pid)
	if !ok {
		t.Skip("ps cannot read the session leader")
	}
	raw, _ := json.Marshal(PidFile{Pid: pid, StartTime: start})
	if err := os.WriteFile(filepath.Join(runDir, PidFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// test:kill-run-reaps-session-descendants (D-442): KillRun ends a descendant
// that left the session's process group and changed its TMPDIR, and only the
// session's: a process of another session stays alive.
func TestKillRunReapsSessionDescendants(t *testing.T) {
	tr := startHoldTree(t)
	other := startOtherSession(t)

	runDir := t.TempDir()
	writePid(t, runDir, tr.leader.Process.Pid)
	killed, err := KillRun(runDir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(killed, tr.orphan) {
		t.Errorf("KillRun reported %v, want the orphan %d among them", killed, tr.orphan)
	}
	if !tr.awaitEOF(t) {
		t.Fatal("the double-forked descendant in another process group survived KillRun")
	}
	if err := other.Process.Signal(syscall.SIGUSR1); err != nil {
		t.Fatal(err)
	}
	if err := other.Wait(); err != nil {
		t.Errorf("the process of another session was killed: %v", err)
	}
}

// test:kill-run-reaps-orphans-after-leader-exit (D-442): the session's orphans
// are still found when the leader is already gone (pid.json names a dead pid).
func TestKillRunReapsOrphansAfterLeaderExit(t *testing.T) {
	tr := startHoldTree(t)
	runDir := t.TempDir()
	writePid(t, runDir, tr.leader.Process.Pid)
	if err := tr.leader.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-tr.gone
	if killed, err := KillRun(runDir); err != nil || !slices.Contains(killed, tr.orphan) {
		t.Fatalf("KillRun = %v, %v; want the orphan %d", killed, err, tr.orphan)
	}
	if !tr.awaitEOF(t) {
		t.Fatal("the orphan survived KillRun after its leader had exited")
	}
}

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
	tree := holdTree{out: pr}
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
	if !tree.awaitEOF(t) {
		t.Fatal("the double-forked descendant survived the command's cleanup")
	}
	stillAlive(t, other)
}
