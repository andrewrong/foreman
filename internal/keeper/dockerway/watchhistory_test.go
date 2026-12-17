package dockerway_test

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// test:docker-watch-records-health-history (D-493): a container that stopped
// and came back is an episode in the service's health history, with the
// container named; docker not answering is not a verdict and records nothing.
func TestDockerWatchRecordsHealthHistory(t *testing.T) {
	t.Parallel()
	r := watchRig(t)
	r.dock.cs = []fakeC{{Name: "web-1", State: "running"}}
	r.tick()
	if got := supervise.ReadHealth(r.svc.Dir); len(got) != 0 {
		t.Fatalf("a healthy service has history: %+v", got)
	}
	r.dock.cs = []fakeC{{Name: "web-1", State: "exited"}}
	r.tick()
	badAt := r.clk.Now()
	r.tick() // still stopped: the same episode
	r.dock.cs = []fakeC{{Name: "web-1", State: "running"}}
	r.tick()
	okAt := r.clk.Now()
	got := supervise.ReadHealth(r.svc.Dir)
	if len(got) != 2 {
		t.Fatalf("history = %+v, want bad then ok", got)
	}
	if got[0].Source != "docker" || got[0].State != supervise.HealthBad || !got[0].At.Equal(badAt) || !strings.Contains(got[0].Detail, "web-1") {
		t.Fatalf("bad event = %+v", got[0])
	}
	if got[1].Source != "docker" || got[1].State != supervise.HealthOK || !got[1].At.Equal(okAt) {
		t.Fatalf("ok event = %+v, want at %v", got[1], okAt)
	}
}
