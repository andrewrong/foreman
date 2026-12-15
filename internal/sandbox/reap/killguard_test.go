package reap

import (
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// recordKills is the signalling the tests pass in: nothing is ever delivered,
// the targets are recorded.
func recordKills() (func(int, syscall.Signal) error, *[]int) {
	var got []int
	return func(pid int, sig syscall.Signal) error {
		if sig != 0 {
			got = append(got, pid)
		}
		return syscall.ESRCH
	}, &got
}

// test:unusable-run-dir-matches-nothing (D-356 1): an empty, relative or root
// directory names no process, as the run directory or as the short TMPDIR.
func TestUnusableRunDirMatchesNothing(t *testing.T) {
	words := []string{"TMPDIR=", "TMPDIR=/", "TMPDIR=//x", "TMPDIR=/var/folders/x/T/", "TMPDIR=rel", "TMPDIR=rel/sub", "TMPDIR=./a"}
	for _, dir := range []string{"", "/", "//", "/.", "/..", "rel", ".", "./a"} {
		for _, w := range words {
			if (tmpMatcher{runDir: dir}).match(w) {
				t.Errorf("run directory %q matches %q", dir, w)
			}
			if (tmpMatcher{runDir: "/no/such/run", short: dir}).match(w) {
				t.Errorf("short TMPDIR %q matches %q", dir, w)
			}
		}
	}
	if !(tmpMatcher{runDir: "/a/run"}).match("TMPDIR=/a/run/tmp") {
		t.Error("a real run directory no longer matches")
	}
}

// test:unusable-run-dir-signals-nothing (D-356 1): every entry point that
// signals does nothing for such a directory, even with a pid.json in the
// working directory. Signalling is a fake here.
func TestUnusableRunDirSignalsNothing(t *testing.T) {
	kill, got := recordKills()
	t.Chdir(t.TempDir())
	start, _, ok := ProcInfo(os.Getpid())
	if !ok {
		t.Skip("ps unavailable")
	}
	pidJSON := `{"pid":` + strconv.Itoa(os.Getpid()) + `,"start_time":"` + start + `"}`
	if err := os.WriteFile(PidFileName, []byte(pidJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"", "/", ".", "rel"} {
		if killed, err := killRun(kill, dir, ""); err != nil || len(killed) != 0 {
			t.Errorf("KillRun(%q) = %v, %v; want nothing", dir, killed, err)
		}
		if pids, err := ScanTmpdir(dir, ""); err != nil || len(pids) != 0 {
			t.Errorf("ScanTmpdir(%q) = %d pids, %v; want none", dir, len(pids), err)
		}
		if n, err := reapStrays(kill, clock.NewFake(time.Unix(0, 0)), 0, nil, dir); err != nil || n != 0 {
			t.Errorf("ReapStrays(%q) = %d, %v; want none", dir, n, err)
		}
	}
	if len(*got) != 0 {
		t.Errorf("%d signals sent for unusable directories", len(*got))
	}
}

// test:test-binary-signals-only-younger-processes (D-356 2): in a test binary a
// process that is older than the binary, and pid 1, are never signalled.
func TestTestBinarySignalsOnlyYoungerProcesses(t *testing.T) {
	kill, got := recordKills()
	out, err := SysOutput("ps", "-axo", "pid=")
	if err != nil {
		t.Skip("ps unavailable")
	}
	old := 0
	for _, f := range strings.Fields(string(out)) {
		if p, _ := strconv.Atoi(f); p > 1 && (old == 0 || p < old) {
			old = p
		}
	}
	child := exec.Command("/bin/sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	signalAll(kill, []int{1, old, child.Process.Pid}, syscall.SIGTERM)
	if want := []int{-child.Process.Pid, child.Process.Pid}; !slices.Equal(*got, want) {
		t.Errorf("signalled %v, want only the child %v", *got, want)
	}
}

// test:signal-targets-guard (D-356 2): the guard of a test binary, on injected
// ps rows. A tie in whole seconds proves nothing; outside tests all pass.
func TestSignalTargetsGuard(t *testing.T) {
	selfReads := 0
	rows := map[int]string{
		100: "50 Wed Dec 9 10:00:05 2026", // the test binary
		200: "1 Wed Dec 9 10:00:04 2026",
		201: "1 Wed Dec 9 10:00:05 2026",
		202: "1 Wed Dec 9 10:00:06 2026",
		203: "100 Wed Dec 9 10:00:05 2026", // its own child, same second
	}
	row := func(pid int, _ string) []string {
		if pid == 100 {
			selfReads++
		}
		return strings.Fields(rows[pid])
	}
	may := targets(true, 100, row)
	for pid, want := range map[int]bool{200: false, 201: false, 202: true, 203: true, 204: false} {
		if may(pid) != want {
			t.Errorf("may signal %d = %v, want %v", pid, !want, want)
		}
	}
	if selfReads != 1 {
		t.Errorf("own start time read %d times, want once", selfReads)
	}
	delete(rows, 100) // own start unknown: only nothing can be proven younger
	if targets(true, 100, row)(202) {
		t.Error("signals a process although the own start time is unknown")
	}
	if !targets(false, 100, row)(200) {
		t.Error("outside a test binary the guard must not hold anything back")
	}
}
