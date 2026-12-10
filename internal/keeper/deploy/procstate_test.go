package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// writePidFile records pid as the running process of s.
func writePidFile(t *testing.T, s *services.Service, pid int) {
	t.Helper()
	start, _, ok := supervise.ProcInfo(pid)
	if !ok {
		t.Fatalf("no process %d", pid)
	}
	if err := os.MkdirAll(filepath.Join(s.Dir, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(supervise.PidFile{Pid: pid, StartTime: start})
	if err := os.WriteFile(filepath.Join(s.Dir, "run", supervise.PidFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// breakPs makes ps unrunnable, as inside a sandbox ("operation not
// permitted"). The caller cannot be parallel.
func breakPs(t *testing.T) {
	t.Helper()
	ps := filepath.Join(t.TempDir(), "ps")
	if err := os.WriteFile(ps, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(supervise.PsEnv, ps)
}

// strayProcess is a live process that is not our child.
func strayProcess(t *testing.T) int {
	t.Helper()
	out, err := exec.Command("sh", "-c", "sleep 300 >/dev/null 2>&1 & echo $!").Output()
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	return pid
}

// unreapedChild starts argv and never waits for it, as the children of the
// keeper image that executed itself again are.
func unreapedChild(t *testing.T, argv ...string) int {
	t.Helper()
	pid, err := syscall.ForkExec(argv[0], argv, &syscall.ProcAttr{Sys: &syscall.SysProcAttr{Setpgid: true}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		var ws syscall.WaitStatus
		if _, err := syscall.Wait4(pid, &ws, syscall.WNOHANG, nil); err == nil {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			_, _ = syscall.Wait4(pid, &ws, 0, nil)
		}
	})
	return pid
}

// gone reports whether pid left the process table; a zombie has not.
func gone(pid int) bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }

// test:status-no-record-not-in-progress (D-369): a service with a current
// version and only the old deploy.log has no record, and nothing is deploying.
func TestStatusNoRecordNotInProgress(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", nil)
	if err := os.MkdirAll(filepath.Join(s.Dir, "releases", "abc"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := link(s.Dir, "abc"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Dir, "deploy.log"), []byte("old format\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if l := line(StatusText(r.home, map[string]*services.Service{"svc": s}), "svc"); !strings.Contains(l, "版本 abc") || strings.Contains(l, "进行中") {
		t.Fatalf("no record, no deploy running: %q", l)
	}
}

// test:keeper-status-unknown-when-ps-fails (D-369): when ps cannot be run a
// recorded process is not called stopped; a pid that does not exist still is.
func TestKeeperStatusUnknownWhenPsFails(t *testing.T) {
	r := newRig(t)
	live, dead := r.service("live", nil), r.service("dead", nil)
	m := map[string]*services.Service{"live": live, "dead": dead}
	writePidFile(t, live, strayProcess(t))
	pid := unreapedChild(t, "/bin/sleep", "300")
	writePidFile(t, dead, pid)
	var ws syscall.WaitStatus
	_ = syscall.Kill(pid, syscall.SIGKILL)
	if _, err := syscall.Wait4(pid, &ws, 0, nil); err != nil {
		t.Fatal(err)
	}
	breakPs(t)
	st := StatusText(r.home, m)
	if l := line(st, "live"); !strings.Contains(l, "状态未知") || strings.Contains(l, "已停止") {
		t.Fatalf("ps cannot run: %q", l)
	}
	if l := line(st, "dead"); !strings.Contains(l, "已停止") {
		t.Fatalf("a dead pid: %q", l)
	}
}

// test:keeper-unknown-process-state-starts-nothing (D-369): with ps failing, a
// restarted keeper neither starts a second copy of a recorded process nor
// signals it, whether it supervises, stops, restarts or deploys.
func TestKeeperUnknownProcessStateStartsNothing(t *testing.T) {
	r := newRig(t)
	s := r.service("svc", func(s *services.Service) { s.Boot = true })
	first := r.commit("ok")
	k, o := newKeeper(r, s)
	if res := r.dep.Deploy(context.Background(), []*services.Service{s}, "", true); res[0].Result != ResultOK {
		t.Fatalf("first deploy: %+v", res)
	}
	r.sup.Stop("svc", time.Second)
	pid := strayProcess(t)
	writePidFile(t, s, pid)
	breakPs(t)
	// A restarted keeper has no memory but pid.json.
	r.sup = &supervise.Supervisor{Clock: r.clk, Pause: func(time.Duration) {}, Notify: k.Out.Send}
	r.dep.Sup, k.Sup = r.sup, r.sup
	untouched := func(step, current string) {
		t.Helper()
		if got, ok := r.sup.Running("svc"); !ok || got != pid {
			t.Fatalf("%s: process = %d %v, want the recorded %d", step, got, ok, pid)
		}
		if gone(pid) {
			t.Fatalf("%s: the process was killed", step)
		}
		if CurrentSHA(s) != current {
			t.Fatalf("%s: current = %q, want %q", step, CurrentSHA(s), current)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := k.Run(ctx); err != nil {
		t.Fatal(err)
	}
	untouched("adopt and supervise", first)
	r.commit("ok ") // a new head, still healthy
	for _, req := range []Request{{Service: "svc", Stop: true}, {Service: "svc", Start: true},
		{Service: "svc", Restart: true}, {Service: "svc", Manual: true}} {
		if err := Enqueue(r.home, req); err != nil {
			t.Fatal(err)
		}
		if err := k.Poll(context.Background()); err != nil {
			t.Fatal(err)
		}
		untouched("request "+strconv.FormatBool(req.Stop)+strconv.FormatBool(req.Start)+strconv.FormatBool(req.Restart), first)
	}
	if got := told(o) + strings.Join(r.notes, "\n"); !strings.Contains(got, "状态未知") || strings.Contains(got, "已停止（owner）") {
		t.Fatalf("the owner was not told: %s", got)
	}
}

// test:keeper-reaps-adopted-children (D-369): a child the keeper adopts after
// executing itself again is waited for when it exits, and one that had already
// exited is waited for at adoption: neither stays <defunct>.
func TestKeeperReapsAdoptedChildren(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	running, exited := r.service("running", nil), r.service("exited", nil)
	k, _ := newKeeper(r, running, exited)
	alive := unreapedChild(t, "/bin/sleep", "300")
	writePidFile(t, running, alive)
	done := unreapedChild(t, "/bin/sleep", "300")
	writePidFile(t, exited, done)
	_ = syscall.Kill(done, syscall.SIGKILL)
	for {
		if _, zombie, ok := supervise.ProcInfo(done); ok && zombie {
			break
		}
		runtime.Gosched()
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := k.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if !gone(done) {
		t.Fatal("a child that exited before adoption is still defunct")
	}
	if pid, ok := r.sup.Running("running"); !ok || pid != alive {
		t.Fatalf("adopted = %d %v, want %d", pid, ok, alive)
	}
	r.sup.Stop("running", time.Second)
	if !gone(alive) {
		t.Fatal("an adopted child that exited is still defunct")
	}
}
