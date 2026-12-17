package dockerway_test

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/healthlog"
)

// test:docker-watch-records-health-history (D-493): a container that stopped
// and came back is an episode in the service's health history, with the
// container named; docker not answering is not a verdict and records nothing.
func TestDockerWatchRecordsHealthHistory(t *testing.T) {
	t.Parallel()
	r := watchRig(t)
	r.dock.cs = []fakeC{{Name: "web-1", State: "running"}}
	r.tick()
	if got := healthlog.Read(r.svc.Dir); len(got) != 0 {
		t.Fatalf("a healthy service has history: %+v", got)
	}
	r.dock.cs = []fakeC{{Name: "web-1", State: "exited"}}
	r.tick()
	badAt := r.clk.Now()
	r.tick() // still stopped: the same episode
	r.dock.cs = []fakeC{{Name: "web-1", State: "running"}}
	r.tick()
	okAt := r.clk.Now()
	got := healthlog.Read(r.svc.Dir)
	if len(got) != 2 {
		t.Fatalf("history = %+v, want bad then ok", got)
	}
	if got[0].Source != "docker" || got[0].State != healthlog.Bad || !got[0].At.Equal(badAt) || !strings.Contains(got[0].Detail, "web-1") {
		t.Fatalf("bad event = %+v", got[0])
	}
	if got[1].Source != "docker" || got[1].State != healthlog.OK || !got[1].At.Equal(okAt) {
		t.Fatalf("ok event = %+v, want at %v", got[1], okAt)
	}
}

// test:docker-watch-records-every-poll (D-501): every container poll is one
// check in the service's health-checks log, a pass or a fail naming the
// container; docker not answering is no verdict and adds none.
func TestDockerWatchRecordsEveryPoll(t *testing.T) {
	t.Parallel()
	r := watchRig(t)
	r.dock.cs = []fakeC{{Name: "web-1", State: "running"}}
	r.tick()
	r.tick()
	r.dock.cs = []fakeC{{Name: "web-1", State: "exited"}}
	r.tick()
	r.dock.down = true
	r.tick()
	got := healthlog.ReadChecks(r.svc.Dir)
	if len(got) != 3 {
		t.Fatalf("checks = %+v, want 2 passes and 1 fail (unknown records none)", got)
	}
	if !got[0].OK || !got[1].OK || got[0].Err != "" {
		t.Errorf("passes = %+v", got[:2])
	}
	if got[2].OK || !strings.Contains(got[2].Err, "web-1") {
		t.Errorf("fail = %+v, want the container named", got[2])
	}
}
