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
// `foreman cpu` keeps two slot files locked while it runs and frees them after.
func TestCpuCommandHoldsSlots(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FOREMAN_CPU_DIR", dir)
	fifos := t.TempDir()
	up, release := filepath.Join(fifos, "up"), filepath.Join(fifos, "rel")
	for _, p := range []string{up, release} {
		if err := syscall.Mkfifo(p, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan int, 1)
	go func() {
		var o, er bytes.Buffer
		done <- Main([]string{"--weight", "medium", "--", "sh", "-c", "echo up >" + up + "; cat " + release + " >/dev/null"}, &o, &er)
	}()
	if _, err := os.ReadFile(up); err != nil {
		t.Fatal(err)
	}
	held := func() int {
		n := 0
		slots, _ := filepath.Glob(filepath.Join(dir, "slot-*"))
		for _, p := range slots {
			f, err := os.OpenFile(p, os.O_RDWR, 0)
			if err != nil {
				continue
			}
			if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
				n++
			}
			f.Close()
		}
		return n
	}
	if n := held(); n != 2 {
		t.Errorf("%d slots held while a medium command runs, want 2", n)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := <-done; code != 0 {
		t.Errorf("exit %d", code)
	}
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
	fifos := t.TempDir()
	up, release := filepath.Join(fifos, "up"), filepath.Join(fifos, "rel")
	for _, p := range []string{up, release} {
		if err := syscall.Mkfifo(p, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan int, 1)
	go func() {
		var o, er bytes.Buffer
		done <- Main([]string{"--weight", "light", "--", "sh", "-c", "echo up >" + up + "; cat " + release + " >/dev/null"}, &o, &er)
	}()
	if _, err := os.ReadFile(up); err != nil {
		t.Fatal(err)
	}
	trimmable := func() bool {
		f, err := os.OpenFile(filepath.Join(cache, shorttmp.GoCacheLockName), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
	}
	if trimmable() {
		t.Error("go cache not locked while the command runs")
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := <-done; code != 0 {
		t.Errorf("exit %d", code)
	}
	if !trimmable() {
		t.Error("go cache still locked after the command ended")
	}
}
