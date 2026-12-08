package dockerway_test

import (
	"strings"
	"sync/atomic"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

func c(state, health string, restarts int) []fakeC {
	return []fakeC{{Name: "web-1", State: state, Health: health, Restarts: restarts, WorkDir: ""}}
}

// test:docker-settle-checks-container-state (D-345): every settle poll reads
// the containers first; exited, dead and unhealthy fail at once without the
// health URL being asked, a restart or "starting" is a bad poll that restarts
// the streak, and the loopback status code decides the rest.
func TestDockerSettleChecksContainerState(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		edit    func(*services.Service)
		poll    func(n int) []fakeC // n=1 is the baseline read before the first wait
		probeOK bool
		result  string
		inspect int // inspects up to the verdict
		probes  int32
		notice  string
	}{
		{name: "exited fails at once", poll: func(n int) []fakeC {
			if n >= 3 {
				return c("exited", "", 0)
			}
			return c("running", "", 0)
		}, probeOK: true, result: deploy.ResultFailed, inspect: 3, probes: 1, notice: "已退出"},
		{name: "dead fails at once", poll: func(n int) []fakeC { return c("dead", "", 0) },
			probeOK: true, result: deploy.ResultFailed, inspect: 2, probes: 0, notice: "已退出"},
		{name: "unhealthy fails at once", poll: func(n int) []fakeC { return c("running", "unhealthy", 0) },
			probeOK: true, result: deploy.ResultFailed, inspect: 2, probes: 0, notice: "unhealthy"},
		{name: "a restart resets the streak", poll: func(n int) []fakeC {
			if n >= 3 {
				return c("running", "", 1)
			}
			return c("running", "", 0)
		}, probeOK: true, result: deploy.ResultOK, inspect: 5, probes: 3},
		{name: "starting never settles", poll: func(n int) []fakeC { return c("running", "starting", 0) },
			probeOK: true, result: deploy.ResultFailed, inspect: 5, probes: 0, notice: "未连续通过"},
		{name: "restarting never settles", poll: func(n int) []fakeC { return c("restarting", "", 0) },
			probeOK: true, result: deploy.ResultFailed, inspect: 5, probes: 0, notice: "未连续通过"},
		{name: "status code decides when containers are fine", poll: func(n int) []fakeC { return c("running", "healthy", 0) },
			probeOK: false, result: deploy.ResultFailed, inspect: 5, probes: 4, notice: "未连续通过"},
		{name: "no health url: container state alone", edit: func(s *services.Service) { s.Health = "" },
			poll: func(n int) []fakeC { return c("running", "", 0) }, probeOK: true, result: deploy.ResultOK, inspect: 3, probes: 0},
		{name: "no containers", poll: func(n int) []fakeC {
			if n == 1 {
				return c("running", "", 0)
			}
			return nil
		}, probeOK: true, result: deploy.ResultFailed, inspect: 2, probes: 0, notice: "没有任何容器"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, tc.edit)
			var probes atomic.Int32
			r.probe = func() bool { probes.Add(1); return tc.probeOK }
			r.dock.poll = tc.poll
			r.commit()
			r.manual("", false)
			if got := r.lastResult(); got != tc.result {
				t.Errorf("result = %q, want %q (notices: %s)", got, tc.result, r.notices())
			}
			if r.dock.inspects != tc.inspect {
				t.Errorf("inspects = %d, want %d", r.dock.inspects, tc.inspect)
			}
			if probes.Load() != tc.probes {
				t.Errorf("health probes = %d, want %d", probes.Load(), tc.probes)
			}
			if tc.notice != "" && !strings.Contains(r.notices(), tc.notice) {
				t.Errorf("notices lack %q: %s", tc.notice, r.notices())
			}
		})
	}
}
