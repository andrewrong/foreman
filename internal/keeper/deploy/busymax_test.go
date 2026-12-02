package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// busyRig is a rig whose waits move the fake clock, so a wait for an idle
// service really takes (fake) time.
func busyRig(t *testing.T, check ...string) (*rig, *services.Service) {
	t.Helper()
	r := newRig(t)
	r.dep.Wait = func(_ context.Context, d time.Duration) error { r.clk.Advance(d); r.waits++; return nil }
	s := r.service("svc", func(s *services.Service) { s.BusyCheck = check })
	return r, s
}

func told(o *fakeOwner) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return strings.Join(o.notices, "\n")
}

// test:keeper-busy-max-proceeds (D-213): a manual deploy waits for an idle
// service at most busy_max (default 1h), then deploys and tells the owner once.
func TestKeeperBusyMaxProceeds(t *testing.T) {
	t.Parallel()
	r, s := busyRig(t, "sh", "-c", "exit 75")
	head := r.commit("ok")
	start := r.clk.Now()
	res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", true))
	if res.Result != ResultOK || CurrentSHA(s) != head {
		t.Fatalf("manual deploy of an always busy service: %+v", res)
	}
	if got := r.clk.Now().Sub(start); got < time.Hour || got > 2*time.Hour {
		t.Fatalf("waited %s, want about busy_max 1h", got)
	}
	if n := strings.Count(r.notices(), "忙了 1 小时，按上限照常部署"); n != 1 {
		t.Fatalf("owner told %d times: %q", n, r.notices())
	}
}

// test:keeper-busy-max-auto (D-213): an automatic deploy of a busy service is
// deferred on disk with its wait shown, and goes out after busy_max.
func TestKeeperBusyMaxAuto(t *testing.T) {
	t.Parallel()
	r, s := busyRig(t, "sh", "-c", "exit 75")
	k, o := newKeeper(r, s)
	ctx := context.Background()
	head := r.commit("ok")
	_ = Enqueue(r.home, Request{ID: "m1", Repo: "acme/app", Files: []string{"main.go"}})
	poll := func() {
		t.Helper()
		if err := k.Poll(ctx); err != nil {
			t.Fatal(err)
		}
	}
	poll()
	if p, ok := readPending(s); !ok || !strings.Contains(p.Why, "等空闲（已等 0 分钟，上限 1 小时）") || CurrentSHA(s) != "" {
		t.Fatalf("busy service not deferred with its wait: %+v", p)
	}
	r.clk.Advance(30 * time.Minute)
	poll()
	if CurrentSHA(s) != "" {
		t.Fatal("deployed before busy_max")
	}
	r.clk.Advance(30 * time.Minute)
	poll()
	if CurrentSHA(s) != head || !strings.Contains(told(o), "忙了 1 小时，按上限照常部署") {
		t.Fatalf("not deployed at busy_max (current %q): %q", CurrentSHA(s), told(o))
	}
}

// test:keeper-busy-check-error-retried (D-213): a failing busy_check counts
// as busy within busy_max, its error is kept, and after busy_max the deploy
// goes on instead of aborting.
func TestKeeperBusyCheckErrorRetried(t *testing.T) {
	t.Parallel()
	r, s := busyRig(t, "sh", "-c", "exit 3")
	head := r.commit("ok")
	res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", false))
	if res.Result != ResultSkipped || !res.Retry || !strings.Contains(res.Detail, "busy_check") || !strings.Contains(res.Detail, "exit status 3") {
		t.Fatalf("a failing busy_check aborted or hid its error: %+v", res)
	}
	r.clk.Advance(time.Hour)
	res = one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", false))
	if res.Result != ResultOK || CurrentSHA(s) != head {
		t.Fatalf("after busy_max: %+v", res)
	}
}

// test:keeper-idle-deploys-immediately (D-213): an idle service is deployed
// at once, without waiting or a busy notice; an owner-stopped service never
// waits at all (D-212).
func TestKeeperIdleDeploysImmediately(t *testing.T) {
	t.Parallel()
	r, s := busyRig(t, "sh", "-c", "exit 0")
	head, start := r.commit("ok"), r.clk.Now()
	if res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", true)); res.Result != ResultOK || CurrentSHA(s) != head {
		t.Fatalf("idle deploy: %+v", res)
	}
	if got := r.clk.Now().Sub(start); got > 5*time.Minute || strings.Contains(r.notices(), "忙了") {
		t.Fatalf("an idle service waited %s or got a busy notice: %q", got, r.notices())
	}

	r2, s2 := busyRig(t, "sh", "-c", "exit 75")
	start = r2.clk.Now()
	if err := os.MkdirAll(filepath.Join(s2.Dir, "run"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s2.Dir, "run", "stopped"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	h2 := r2.commit("ok")
	if res := one(t, r2.dep.Deploy(context.Background(), []*services.Service{s2}, "", true)); res.Result != ResultOK || CurrentSHA(s2) != h2 {
		t.Fatalf("stopped service deploy: %+v", res)
	}
	if got := r2.clk.Now().Sub(start); got > 5*time.Minute {
		t.Fatalf("a stopped service waited %s for idle", got)
	}
}
