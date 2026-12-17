package checks_test

import (
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/healthlog"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

const (
	healthDown = "服务 ext 健康检查已连续失败 3 次，请检查服务"
	healthUp   = "服务 ext 的健康检查已恢复"
)

// test:check-health-fail-after-three-failures (D-480): a live host or
// external service with a health URL is one owner notice after 3 consecutive
// failed checks, none while it keeps failing, one recovery notice when it
// answers again, and a success in between starts the count over.
func TestCheckHealthFailAfterThreeFailures(t *testing.T) {
	t.Parallel()
	r := newRig(t, ext)
	r.live("ext")
	r.healthy = false
	r.ticks(2)
	r.expect()
	r.healthy = true
	r.tick()
	r.healthy = false
	r.ticks(2)
	r.expect() // 2 + 2 failures around a success are not 3 in a row
	r.tick()
	r.expect(healthDown)
	if got, want := supervise.CheckText(r.svc("ext").Dir), "；检查问题：健康检查已连续失败 3 次"+r.sinceText(); got != want {
		t.Fatalf("status text %q, want %q", got, want)
	}
	r.ticks(5)
	r.expect() // one notice per episode
	r.healthy = true
	r.tick()
	r.expect(healthUp)
	if got := supervise.CheckText(r.svc("ext").Dir); got != "" {
		t.Fatalf("status text after recovery: %q", got)
	}
	r.ticks(3)
	r.expect()
}

// test:check-skips-stopped-and-install (D-480): a service that is not running
// has no health to fail and does not count failures toward the notice, and an
// install service has no process or log: its error lines are nobody's alert.
func TestCheckSkipsStoppedAndInstall(t *testing.T) {
	t.Parallel()
	r := newRig(t, ext+`
[services.tool]
way = "install"
repo = "acme/tool"
artifacts = ["tool"]
install_dir = "/opt/tool"
`)
	r.healthy = false
	r.ticks(5)
	r.expect() // ext has no process: 5 failures count for nothing
	r.live("ext")
	r.ticks(2)
	r.expect() // and the count starts at the first live check
	r.healthy = true
	r.appendLog("tool", errLines(60))
	r.ticks(25)
	r.expect()
}

// test:check-off-disables-checker (D-480): a checker named in off is silent
// even where its condition holds, and one that was alerting is dropped
// without a recovery notice when it is turned off.
func TestCheckOffDisablesChecker(t *testing.T) {
	t.Parallel()
	r := newRig(t, extWith(`off = ["health_fail", "error_spike", "quiet", "disk_growth"]
quiet_after = "1m"`))
	r.live("ext")
	r.healthy = false
	r.ticks(3)
	r.window("ext", 50)
	r.expect()

	r = newRig(t, ext)
	r.live("ext")
	r.healthy = false
	r.ticks(3)
	r.expect(healthDown)
	r.declare(extWith(`off = ["health_fail"]`))
	r.tick()
	r.expect()
	if got := supervise.CheckText(r.svc("ext").Dir); got != "" {
		t.Fatalf("a checker turned off still shows %q", got)
	}
}

// test:check-state-survives-restart (D-480): the failure count and the open
// episode are read from run/ again by a keeper that starts fresh, so a restart
// repeats no notice and loses no count.
func TestCheckStateSurvivesRestart(t *testing.T) {
	t.Parallel()
	r := newRig(t, ext)
	r.live("ext")
	r.healthy = false
	r.ticks(2)
	r.restart()
	r.tick()
	r.expect(healthDown) // 2 before the restart + 1 after
	r.restart()
	r.tick()
	r.expect()
	r.restart()
	r.healthy = true
	r.tick()
	r.expect(healthUp)
	r.restart()
	r.tick()
	r.expect()
}

// test:check-poll-is-once-a-minute (D-480): the keeper polls every few
// seconds, a check runs at most once a minute of the keeper's clock.
func TestCheckPollIsOnceAMinute(t *testing.T) {
	t.Parallel()
	r := newRig(t, ext)
	r.live("ext")
	r.healthy = false
	r.c.Poll(t.Context(), r.all)
	for range 8 {
		r.clk.Advance(5 * time.Second)
		r.c.Poll(t.Context(), r.all)
	}
	r.ticks(1)
	r.expect() // the first poll and the one a minute later are 2 checks, not 10
	r.tick()
	r.expect(healthDown)
}

// test:check-records-health-history (D-493): the failed health check that
// became a problem and its recovery are one episode in the service's health
// history, at the times the keeper's clock gave them.
func TestCheckRecordsHealthHistory(t *testing.T) {
	t.Parallel()
	r := newRig(t, ext)
	r.live("ext")
	r.healthy = false
	r.ticks(3)
	badAt := r.clk.Now()
	r.ticks(2)
	r.healthy = true
	r.tick()
	okAt := r.clk.Now()
	got := healthlog.Read(r.svc("ext").Dir)
	if len(got) != 2 {
		t.Fatalf("history = %+v, want bad then ok", got)
	}
	if got[0].Source != "health_fail" || got[0].State != healthlog.Bad || !got[0].At.Equal(badAt) || got[0].Detail != "健康检查已连续失败 3 次" {
		t.Fatalf("bad event = %+v, want health_fail at %v", got[0], badAt)
	}
	if got[1].Source != "health_fail" || got[1].State != healthlog.OK || !got[1].At.Equal(okAt) {
		t.Fatalf("ok event = %+v, want at %v", got[1], okAt)
	}
}
