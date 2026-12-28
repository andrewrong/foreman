package cpubudget

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/andrewrong/foreman/internal/shorttmp"
)

func niceOfShell(t *testing.T) int {
	t.Helper()
	out, err := exec.Command("sh", "-c", "ps -o ni= -p $$").Output()
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return n
}

// test:cpu-command-runs-under-budget (D-604): `foreman cpu -- <cmd>` runs the
// command through the CPU budget (nice, GOMAXPROCS from its weight), passes its
// output and exit status through, and refuses a call without a command.
func TestCpuCommandRunsUnderBudget(t *testing.T) {
	t.Setenv("FOREMAN_CPU_DIR", t.TempDir())
	t.Setenv("GOMAXPROCS", "")
	os.Unsetenv("GOMAXPROCS") // restored by the Setenv cleanup
	base := niceOfShell(t)
	var o, er bytes.Buffer
	code := Main([]string{"--weight", "light", "--", "sh", "-c", "echo $GOMAXPROCS $(ps -o ni= -p $$); exit 3"}, &o, &er)
	if code != 3 {
		t.Errorf("exit %d, want the command's 3\n%s", code, er.String())
	}
	if want := "2 " + strconv.Itoa(min(base+10, 20)); strings.TrimSpace(o.String()) != want {
		t.Errorf("output %q, want %q (GOMAXPROCS of a light run, niceness +10)", o.String(), want)
	}
	for _, args := range [][]string{{}, {"--"}, {"--weight", "bogus", "--", "true"}} {
		if code := Main(args, &o, &er); code != 2 {
			t.Errorf("%v: exit %d, want a usage error", args, code)
		}
	}
}

// test:cpu-command-holds-slots (D-604): a medium command started through
// whileRunning runs `foreman cpu --weight <weight> -- <child>` with a child that
// signals it is up and then waits, calls check while the child lives, then lets
// it end and requires a clean exit.
func whileRunning(t *testing.T, weight string, check func()) {
	t.Helper()
	up, release := fifo(t), fifo(t)
	done := make(chan int, 1)
	go func() {
		var o, er bytes.Buffer
		done <- Main([]string{"--weight", weight, "--", "sh", "-c", "echo up >" + up + "; cat " + release + " >/dev/null"}, &o, &er)
	}()
	if _, err := os.ReadFile(up); err != nil {
		t.Fatal(err)
	}
	check()
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := <-done; code != 0 {
		t.Errorf("exit %d", code)
	}
}

// flockHeld reports whether another open file description holds a lock on path.
func flockHeld(path string) bool {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return false
	}
	defer f.Close()
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil
}

// `foreman cpu` keeps two slot files locked while it runs and frees them after.
func TestCpuCommandHoldsSlots(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FOREMAN_CPU_DIR", dir)
	held := func() int {
		n := 0
		slots, _ := filepath.Glob(filepath.Join(dir, "slot-*"))
		for _, p := range slots {
			if flockHeld(p) {
				n++
			}
		}
		return n
	}
	whileRunning(t, "medium", func() {
		if n := held(); n != 2 {
			t.Errorf("%d slots held while a medium command runs, want 2", n)
		}
	})
	if n := held(); n != 0 {
		t.Errorf("%d slots still held after the command ended", n)
	}
}

// test:cpu-command-holds-go-cache-lock (D-599, D-604): the command started by
// `foreman cpu` holds the shared in-use lock of its GOCACHE for as long as it
// runs, so a cache trim (exclusive lock) cannot start under it.
func TestCpuCommandHoldsGoCacheLock(t *testing.T) {
	t.Setenv("FOREMAN_CPU_DIR", t.TempDir())
	cache := t.TempDir()
	t.Setenv("GOCACHE", cache)
	lock := filepath.Join(cache, shorttmp.GoCacheLockName)
	whileRunning(t, "light", func() {
		if !flockHeld(lock) {
			t.Error("go cache not locked while the command runs")
		}
	})
	if flockHeld(lock) {
		t.Error("go cache still locked after the command ended")
	}
}

// A process the command leaves behind still has the slot files open; the slots
// are free all the same once the command has ended (D-604).
func TestCpuCommandFreesSlotsOfLeftoverProcess(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FOREMAN_CPU_DIR", dir)
	release := fifo(t)
	var o, er bytes.Buffer
	if code := Main([]string{"--weight", "medium", "--", "sh", "-c", "cat " + release + " >/dev/null 2>&1 &"}, &o, &er); code != 0 {
		t.Fatalf("exit %d\n%s", code, er.String())
	}
	defer func() { // end the leftover
		if err := os.WriteFile(release, nil, 0o600); err != nil {
			t.Error(err)
		}
	}()
	slots, _ := filepath.Glob(filepath.Join(dir, "slot-*"))
	for _, p := range slots {
		if flockHeld(p) {
			t.Errorf("%s still held by a leftover process", filepath.Base(p))
		}
	}
}
