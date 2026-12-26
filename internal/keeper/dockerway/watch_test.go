package dockerway_test

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/dockerway"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// watchRig is a rig whose service is deployed and running, with the watcher
// wired into the keeper the way cmd/foreman wires it (D-472).
func watchRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t, nil)
	r.manual(r.commit(), false)
	if len(r.dock.cs) != 1 || r.dock.cs[0].State != "running" {
		t.Fatalf("setup: the deploy did not leave a running container: %+v", r.dock.cs)
	}
	r.owner = &upOwner{answers: map[string]string{}}
	r.keeper.DockerWatch = (&dockerway.Watcher{Way: r.way, Clock: r.clk, Owner: r.owner, Notify: r.dep.Notify}).Poll
	r.mu.Lock()
	r.notes = nil
	r.mu.Unlock()
	return r
}

// tick runs one keeper round a watch interval after the last one.
func (r *rig) tick() {
	r.t.Helper()
	r.clk.Advance(dockerway.DefaultWatchEvery)
	if err := r.keeper.Poll(context.Background()); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) status() string {
	return deploy.StatusText(r.home, map[string]*services.Service{"web": r.svc}, "")
}

func (r *rig) count(sub string) int { return strings.Count(r.notices(), sub) }

// test:docker-watch-reports-stopped-container (D-472): after the deploy has
// settled, a container that exited is found by the keeper's next watch and
// `foreman status` shows the service as stopped, naming the container.
func TestDockerWatchReportsStoppedContainer(t *testing.T) {
	t.Parallel()
	r := watchRig(t)
	r.dock.cs = []fakeC{{Name: "web-1", State: "exited"}}
	r.tick()
	if got := r.status(); !strings.Contains(got, "已停止") || !strings.Contains(got, "web-1") {
		t.Fatalf("status = %q, want the stopped container web-1", got)
	}
}

// test:docker-watch-notifies-once-per-transition (D-472): trouble that lasts
// two checks is ONE owner notice; further checks of the same (or a changed
// kind of) trouble say nothing more; a single bad check is not reported.
func TestDockerWatchNotifiesOncePerTransition(t *testing.T) {
	t.Parallel()
	r := watchRig(t)
	r.dock.cs = []fakeC{{Name: "web-1", State: "running", Health: "unhealthy"}}
	r.tick()
	if n := r.notices(); n != "" {
		t.Fatalf("one bad check already notified: %q", n)
	}
	r.tick()
	if got := r.notices(); !strings.Contains(got, "服务 web 的 docker 容器不健康") || !strings.Contains(got, "web-1") {
		t.Fatalf("notice after two bad checks = %q", got)
	}
	r.dock.cs = []fakeC{{Name: "web-1", State: "running", Health: "unhealthy", Restarts: 3}} // same kind, new detail
	r.tick()
	r.tick()
	if got := r.count("服务 web"); got != 1 {
		t.Fatalf("notices = %d, want 1:\n%s", got, r.notices())
	}
}

// test:docker-watch-ignores-single-blip (D-472): one bad check followed by a
// good one sends nothing, and the counter starts again afterwards.
func TestDockerWatchIgnoresSingleBlip(t *testing.T) {
	t.Parallel()
	r := watchRig(t)
	bad, good := []fakeC{{Name: "web-1", State: "exited"}}, []fakeC{{Name: "web-1", State: "running"}}
	for _, cs := range [][]fakeC{bad, good, bad, good} {
		r.dock.cs = cs
		r.tick()
	}
	if n := r.notices(); n != "" {
		t.Fatalf("a blip notified: %q", n)
	}
}

// test:docker-watch-notifies-recovery (D-472): the container coming back after
// an asked-about stop is ONE recovery notice; running checks after that are quiet.
func TestDockerWatchNotifiesRecovery(t *testing.T) {
	t.Parallel()
	r := watchRig(t)
	r.dock.cs = []fakeC{{Name: "web-1", State: "exited"}}
	r.tick()
	r.tick()
	r.dock.cs = []fakeC{{Name: "web-1", State: "running"}}
	r.tick()
	r.tick()
	if got := r.count("服务 web 已恢复运行"); got != 1 {
		t.Fatalf("recovery notices = %d:\n%s", got, r.notices())
	}
	if got := r.count("服务 web"); got != 1 || r.owner.count() != 1 {
		t.Fatalf("notices = %d, asks = %d, want the recovery and the stop ask:\n%s", got, r.owner.count(), r.notices())
	}
}

// test:docker-watch-is-rate-limited (D-472): the watch inspects docker once
// per interval of the keeper's clock, not on every poll tick.
func TestDockerWatchIsRateLimited(t *testing.T) {
	t.Parallel()
	r := watchRig(t)
	r.tick()
	before := r.dock.inspects
	for range 5 {
		r.clk.Advance(dockerway.DefaultWatchEvery / 10)
		if err := r.keeper.Poll(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if r.dock.inspects != before {
		t.Fatalf("docker inspected %d times inside one interval", r.dock.inspects-before)
	}
	r.clk.Advance(dockerway.DefaultWatchEvery)
	if err := r.keeper.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.dock.inspects == before {
		t.Fatal("no check after the interval passed")
	}
}

// test:docker-status-shows-container-state (D-472): `foreman status` shows
// the container state the watch last saw, like a host service: running,
// stopped, unhealthy (container health or the declared health URL) and unknown
// (docker silent, or not yet checked).
func TestDockerStatusShowsContainerState(t *testing.T) {
	t.Parallel()
	r := watchRig(t)
	if got := r.status(); !strings.Contains(got, "状态未知") {
		t.Fatalf("before the first check: %q", got)
	}
	r.tick()
	if got := r.status(); !strings.Contains(got, "运行中") {
		t.Fatalf("healthy: %q", got)
	}
	r.probe = func() bool { return false }
	r.tick()
	if got := r.status(); !strings.Contains(got, "不健康") || !strings.Contains(got, "健康检查") {
		t.Fatalf("health URL down: %q", got)
	}
	r.probe = func() bool { return true }
	r.tick() // a good check between, so none of these is two bad ones in a row
	r.dock.cs = []fakeC{{Name: "web-1", State: "running", Health: "unhealthy"}}
	r.tick()
	if got := r.status(); !strings.Contains(got, "不健康") {
		t.Fatalf("container unhealthy: %q", got)
	}
	r.dock.cs = []fakeC{{Name: "web-1", State: "running"}}
	r.tick()
	r.dock.down = true
	r.tick()
	if got := r.status(); !strings.Contains(got, "状态未知") {
		t.Fatalf("docker down: %q", got)
	}
}
