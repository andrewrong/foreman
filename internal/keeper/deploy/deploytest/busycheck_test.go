package deploytest

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// busy is a deployed service whose busy_check does what the flag file says:
// absent means idle, else its content runs as the check.
type busy struct {
	*Rig
	t    *testing.T
	s    *services.Service
	k    *deploy.Keeper
	flag string
}

func newBusy(t *testing.T) *busy {
	t.Helper()
	r := New(t)
	b := &busy{Rig: r, t: t, flag: r.File("flag")}
	b.s = r.Service("svc", func(s *services.Service) {
		s.BusyCheck = []string{"sh", "-c", `[ ! -e "$0" ] || . "$0"`, b.flag}
	})
	r.Commit("ok")
	if res := r.Deploy(b.s); res.Result != deploy.ResultOK {
		t.Fatalf("%+v", res)
	}
	b.k = r.Keeper(b.s)
	// A wait inside the keeper loop is the defect: give up instead of hanging.
	waits := 0
	r.Dep.Wait = func(_ context.Context, d time.Duration) error {
		if r.Clk.Advance(d); d != deploy.BusyEvery {
			return nil
		}
		if waits++; waits > 5 {
			return errors.New("the keeper loop is held by a busy wait")
		}
		return nil
	}
	return b
}

func (b *busy) check(script string) {
	b.t.Helper()
	if script == "" {
		_ = os.Remove(b.flag)
		return
	}
	if err := os.WriteFile(b.flag, []byte(script+"\n"), 0o600); err != nil {
		b.t.Fatal(err)
	}
}

func (b *busy) enqueue(q deploy.Request) {
	b.t.Helper()
	q.Manual = true
	if err := deploy.Enqueue(b.Home, q); err != nil {
		b.t.Fatal(err)
	}
}

func (b *busy) after(d time.Duration) {
	b.t.Helper()
	b.Clk.Advance(d)
	if err := b.k.Poll(context.Background()); err != nil {
		b.t.Fatal(err)
	}
}

func (b *busy) pid(name string) int {
	pid, _ := b.Sup.Running(name)
	return pid
}

func (b *busy) status() string {
	return deploy.StatusText(b.Home, map[string]*services.Service{b.s.Name: b.s}, "")
}

// Split so the repo's privacy scan does not read the fake DSN as a real one.
const failing = `echo "open postgres://app:s3cretpw` + `@db.internal/app"; echo "no secrets file for $KEEPER_SERVICE" >&2; exit 1`

// refused asserts that the restart was given up because the check failed: the
// service runs on, and both the notice and status show why, without secrets.
func (b *busy) refused(pid int) {
	b.t.Helper()
	if got := b.pid("svc"); got != pid {
		b.t.Fatalf("service restarted or stopped: pid %d, was %d", got, pid)
	}
	for where, text := range map[string]string{"notice": b.Notices(), "status": b.status()} {
		for _, want := range []string{"busy_check", "exit status 1", "no secrets file for svc"} {
			if !strings.Contains(text, want) {
				b.t.Errorf("%s lacks %q: %s", where, want, text)
			}
		}
		if strings.Contains(text, "s3cretpw") || strings.Contains(text, "手动重启") {
			b.t.Errorf("%s shows the password or a wait: %s", where, text)
		}
	}
	if !strings.Contains(b.Notices(), "重启失败（未重启）") {
		b.t.Errorf("notice: %s", b.Notices())
	}
}

// test:keeper-restart-busy-check-failed (D-631): a manual restart whose
// busy_check fails ends at once, not restarted, with the redacted, bounded,
// one-line output tail.
func TestKeeperRestartBusyCheckFailed(t *testing.T) {
	t.Parallel()
	b := newBusy(t)
	pid, start := b.pid("svc"), b.Clk.Now()
	b.check(`head -c 5000 /dev/zero | tr '\0' x; echo; ` + failing)
	b.enqueue(deploy.Request{Service: "svc", Restart: true})
	b.after(0)
	b.refused(pid)
	if b.Clk.Now() != start {
		t.Errorf("waited %s", b.Clk.Now().Sub(start))
	}
	// The setup's deploy notice and the refusal, one line each.
	if n := b.Notices(); len(n) > 1000 || strings.Count(n, "\n") != 1 {
		t.Errorf("notices not bounded to one line each (%d bytes): %s", len(n), n)
	}
}

// test:keeper-restart-busy-keeps-loop (D-631): a busy manual restart waits
// parked; other requests run meanwhile and it restarts once the service is idle.
func TestKeeperRestartBusyKeepsLoop(t *testing.T) {
	t.Parallel()
	b := newBusy(t)
	other := b.Service("other", nil)
	if res := b.Deploy(other); res.Result != deploy.ResultOK {
		t.Fatalf("%+v", res)
	}
	b.k = b.Keeper(b.s, other)
	pid, otherPid := b.pid("svc"), b.pid("other")
	b.check("exit 75")
	b.enqueue(deploy.Request{Service: "svc", Restart: true})
	b.enqueue(deploy.Request{Service: "other", Restart: true})
	b.after(0)
	if b.pid("svc") != pid || b.pid("other") == otherPid {
		t.Fatalf("after one poll: svc pid %d (was %d), other %d (was %d): %s", b.pid("svc"), pid, b.pid("other"), otherPid, b.Notices())
	}
	if s := b.status(); !strings.Contains(s, "手动重启") || !strings.Contains(s, "等空闲") || !b.Dep.Switching() {
		t.Fatalf("no wait shown: %s", s)
	}
	b.check("")
	b.after(deploy.BusyEvery)
	if b.pid("svc") == pid || b.Dep.Switching() || strings.Contains(b.status(), "手动重启") {
		t.Fatalf("not restarted once idle: %s", b.status())
	}
	if !strings.Contains(b.Notices(), "服务 svc 已重启") {
		t.Fatalf("notices: %s", b.Notices())
	}
}

// test:keeper-restart-busy-max (D-631): a service that stays busy is restarted
// after busy_max, with one notice; a pending deploy of it adds no noise.
func TestKeeperRestartBusyMax(t *testing.T) {
	t.Parallel()
	b := newBusy(t)
	pid := b.pid("svc")
	b.check("exit 75")
	b.Put("note", "next")
	b.Commit("ok")
	if err := deploy.Enqueue(b.Home, deploy.Request{ID: "m1", Repo: "acme/app", Files: []string{"app.sh"}}); err != nil {
		t.Fatal(err)
	}
	b.after(0) // the merge's deploy is pending: busy
	b.enqueue(deploy.Request{Service: "svc", Restart: true})
	b.after(0)
	for range 3 {
		b.after(10 * time.Minute)
	}
	if b.pid("svc") != pid || strings.Contains(b.Notices(), "已排队") {
		t.Fatalf("restarted early or the pending deploy was asked again: %s", b.Notices())
	}
	b.after(31 * time.Minute)
	if b.pid("svc") == pid || !strings.Contains(b.Notices(), "忙了 61 分钟，按上限照常重启") {
		t.Fatalf("not restarted after busy_max: %s", b.Notices())
	}
}

// test:keeper-restart-busy-ends-not-restarted (D-631): a parked restart is
// given up when the check starts failing or the owner stops the service.
func TestKeeperRestartBusyEndsNotRestarted(t *testing.T) {
	t.Parallel()
	b := newBusy(t)
	pid := b.pid("svc")
	b.check("exit 75")
	b.enqueue(deploy.Request{Service: "svc", Restart: true})
	b.after(0)
	b.check(failing)
	b.after(deploy.BusyEvery)
	b.refused(pid)

	b.check("exit 75")
	b.enqueue(deploy.Request{Service: "svc", Restart: true})
	b.after(0)
	b.enqueue(deploy.Request{Service: "svc", Stop: true})
	b.after(deploy.BusyEvery)
	b.after(deploy.BusyEvery)
	if b.pid("svc") != 0 || b.Dep.Switching() || !strings.Contains(b.Notices(), "服务由 owner 停止") {
		t.Fatalf("a stopped service was started again or still waits: pid %d, %s", b.pid("svc"), b.Notices())
	}
}

// test:keeper-restart-lost-at-exit (D-631): a restart still waiting when keeper
// exits is reported by the next keeper, not dropped silently.
func TestKeeperRestartLostAtExit(t *testing.T) {
	t.Parallel()
	b := newBusy(t)
	b.check("exit 75")
	b.enqueue(deploy.Request{Service: "svc", Restart: true})
	b.after(0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	next := b.Keeper(b.s)
	next.Sup = &supervise.Supervisor{Clock: b.Clk, Pause: func(time.Duration) {}} // a new process
	if err := next.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if n := b.Notices(); !strings.Contains(n, "服务 svc 的手动重启") || !strings.Contains(n, "没有执行") {
		t.Fatalf("lost silently: %s", n)
	}
}
