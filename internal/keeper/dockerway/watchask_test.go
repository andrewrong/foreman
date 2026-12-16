package dockerway_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/dockerway"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

func exited() []fakeC { return []fakeC{{Name: "web-1", State: "exited"}} }

// ups counts the compose up calls made so far.
func (r *rig) ups() int {
	n := 0
	for _, c := range r.dock.composeCalls() {
		if subOf(c) == "up -d --no-build" {
			n++
		}
	}
	return n
}

// asked drives a stop that nobody did through foreman until the owner is asked.
func (r *rig) asked() ask.Ask {
	r.t.Helper()
	r.dock.cs = exited()
	r.tick()
	r.tick()
	if r.owner.count() != 1 {
		r.t.Fatalf("asks after two stopped checks = %d", r.owner.count())
	}
	return r.owner.asks[0]
}

// test:docker-stop-asks-owner (D-479): a container that went down without
// foreman stopping it is a question to the owner after two checks, with the
// restart button recommended; no stopped notice and no compose call follow.
func TestDockerStopAsksOwner(t *testing.T) {
	t.Parallel()
	r := watchRig(t)
	base := r.ups()
	r.dock.cs = exited()
	r.tick()
	if r.owner.count() != 0 {
		t.Fatalf("one bad check already asked: %+v", r.owner.asks)
	}
	r.tick()
	r.tick()
	if r.owner.count() != 1 {
		t.Fatalf("asks = %d, want 1", r.owner.count())
	}
	a := r.owner.asks[0]
	if err := a.Validate(); err != nil {
		t.Fatalf("the ask is not sendable: %v", err)
	}
	if !strings.HasPrefix(a.ID, "keeper-dn-web-") || a.Subject != "web" || a.Category != "B" || a.Recommended != "restart" ||
		a.Title != "服务 web 的容器停了，要重启吗？" || !strings.Contains(a.Situation, "容器 web-1 已停止（exited）") {
		t.Fatalf("ask = %+v", a)
	}
	if len(a.Options) != 2 || a.Options[0].ID != "restart" || a.Options[0].Label != "重启" || a.Options[1].ID != "ignore" {
		t.Fatalf("options = %+v", a.Options)
	}
	if n := r.notices(); n != "" || r.ups() != base {
		t.Fatalf("notices %q, compose ups %d (was %d): keeper must only ask", n, r.ups(), base)
	}
}

// test:docker-stop-status-shows-pending-ask (D-479): while the question is
// open `foreman status` says the stop was not foreman's and the owner decides.
func TestDockerStopStatusShowsPendingAsk(t *testing.T) {
	t.Parallel()
	r := watchRig(t)
	r.dock.cs = exited()
	r.tick()
	if got := r.status(); strings.Contains(got, "等待 owner 决定") {
		t.Fatalf("status before the ask: %q", got)
	}
	r.tick()
	if got := r.status(); !strings.Contains(got, "已停止（非 foreman 停止，等待 owner 决定）") {
		t.Fatalf("status with the ask open: %q", got)
	}
}

// test:docker-stop-restart-on-approval (D-479): the owner's restart answer
// recreates the project once (the D-478 start path), tells the owner it
// worked, and neither asks again nor sends a second recovery notice.
func TestDockerStopRestartOnApproval(t *testing.T) {
	t.Parallel()
	r := watchRig(t)
	base := r.ups()
	a := r.asked()
	r.tick()
	if r.ups() != base {
		t.Fatal("restarted before the owner answered")
	}
	r.owner.answer(a, "restart")
	r.tick()
	if r.ups() != base+1 {
		t.Fatalf("compose ups = %d, want %d", r.ups(), base+1)
	}
	r.tick()
	r.tick()
	if want := "服务 web 已按你的决定重启（docker compose up），容器已运行"; r.notices() != want {
		t.Fatalf("notices = %q, want %q", r.notices(), want)
	}
	if r.ups() != base+1 || r.owner.count() != 1 {
		t.Fatalf("ups %d, asks %d: the answer was acted on twice", r.ups(), r.owner.count())
	}
}

// test:docker-stop-restart-failure-notified (D-479): a restart that fails is
// told to the owner and never retried by itself.
func TestDockerStopRestartFailureNotified(t *testing.T) {
	t.Parallel()
	r := watchRig(t)
	r.dock.compose = func(_ context.Context, sub string, _ dockerway.Cmd) (string, error) {
		if sub == "up" {
			return "", errors.New("port is already allocated")
		}
		return "", nil
	}
	base := r.ups()
	a := r.asked()
	r.owner.answer(a, "restart")
	r.tick()
	r.tick()
	r.tick()
	got := r.notices()
	if !strings.Contains(got, "服务 web 按你的决定重启失败") || !strings.Contains(got, "port is already allocated") || strings.Count(got, "\n") != 0 {
		t.Fatalf("notices = %q", got)
	}
	if r.ups() != base+1 || r.owner.count() != 1 {
		t.Fatalf("ups %d (was %d), asks %d: the failed restart was retried or re-asked", r.ups(), base, r.owner.count())
	}
}

// test:docker-stop-ignore-asks-once-per-episode (D-479): ignore leaves the
// service down without another question; once it ran again and goes down
// again the owner is asked again, with a new question.
func TestDockerStopIgnoreAsksOncePerEpisode(t *testing.T) {
	t.Parallel()
	r := watchRig(t)
	base := r.ups()
	a := r.asked()
	r.owner.answer(a, "ignore")
	for range 4 {
		r.tick()
	}
	if r.owner.count() != 1 || r.ups() != base || r.notices() != "" {
		t.Fatalf("asks %d, ups %d (was %d), notices %q after ignore", r.owner.count(), r.ups(), base, r.notices())
	}
	if got := r.status(); strings.Contains(got, "等待 owner 决定") {
		t.Fatalf("status still waits for the owner: %q", got)
	}
	r.dock.cs = []fakeC{{Name: "web-1", State: "running"}}
	r.tick()
	r.dock.cs = exited()
	r.tick()
	r.tick()
	if r.owner.count() != 2 || r.owner.asks[1].ID == a.ID {
		t.Fatalf("second episode: %d asks, ids %q %q", r.owner.count(), a.ID, r.owner.asks[len(r.owner.asks)-1].ID)
	}
}

// test:docker-stop-owner-command-clears-ask (D-479): foreman stop or foreman
// start decides the matter, so an answer that arrives afterwards moves nothing.
func TestDockerStopOwnerCommandClearsAsk(t *testing.T) {
	t.Parallel()
	r := watchRig(t)
	a := r.asked()
	r.dep.StopService(context.Background(), r.svc)
	r.tick()
	if got := r.status(); !strings.Contains(got, "已停止（owner 停止）") {
		t.Fatalf("status after foreman stop: %q", got)
	}
	r.dep.StartService(context.Background(), r.svc)
	afterStart := r.ups()
	r.owner.answer(a, "restart")
	r.tick()
	r.tick()
	if r.ups() != afterStart {
		t.Fatalf("a late answer restarted the service: ups %d, want %d", r.ups(), afterStart)
	}
	if got := r.status(); !strings.Contains(got, "运行中") {
		t.Fatalf("status after foreman start: %q", got)
	}
}

// test:docker-unreachable-notified-once (D-479): a docker that does not answer
// is one notice per outage, with no button; status stays unknown; after it
// recovered and failed again the owner hears of it again.
func TestDockerUnreachableNotifiedOnce(t *testing.T) {
	t.Parallel()
	r := watchRig(t)
	r.tick()
	r.dock.down = true
	for range 3 {
		r.tick()
	}
	want := "docker 守护进程没有答复，无法确认服务 web 的容器状态；状态显示为未知，恢复后会再检查"
	if r.notices() != want || r.owner.count() != 0 {
		t.Fatalf("notices %q, asks %d, want one notice and no ask", r.notices(), r.owner.count())
	}
	if got := r.status(); !strings.Contains(got, "状态未知") {
		t.Fatalf("status = %q", got)
	}
	r.dock.down = false
	r.tick()
	r.tick()
	r.dock.down = true
	r.tick()
	if got := r.count("docker 守护进程没有答复"); got != 2 || r.count("已恢复运行") != 0 {
		t.Fatalf("notices after the second outage:\n%s", r.notices())
	}
}

// test:docker-unreachable-keeps-ask (D-479): docker not answering in the
// middle of an open question is not a new episode: the same stop is not asked
// about again once docker answers.
func TestDockerUnreachableKeepsAsk(t *testing.T) {
	t.Parallel()
	r := watchRig(t)
	r.asked()
	r.dock.down = true
	r.tick()
	r.dock.down = false
	r.tick()
	r.tick()
	if r.owner.count() != 1 {
		t.Fatalf("asks = %d, want the one open question", r.owner.count())
	}
}
