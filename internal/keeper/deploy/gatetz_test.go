package deploy

import (
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// test:keeper-deploy-gate-retry-shows-local-time (D-625): the "预计 HH:MM 后重试"
// in the status line is the owner's local clock time, like the other times in
// the line, not the UTC the fake clock (and pending.json) carries.
// Not parallel: it swaps time.Local, and parallel tests wait for it to finish.
func TestKeeperDeployGateRetryShowsLocalTime(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("+08", 8*3600)
	t.Cleanup(func() { time.Local = old })

	for _, tc := range []struct {
		name, want string
		arm        func(g *gateRig)
	}{
		{"min-interval", "最小间隔 30m0s（合批），预计 20:30 后重试", func(*gateRig) {}}, // first deploy 12:00 UTC + 30m
		{"cooldown", "冷却到 20:40，预计 20:40 后重试", func(g *gateRig) { g.dep.cooldown["svc"] = g.clk.Now().Add(40 * time.Minute) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newGateRig(t)
			tc.arm(g)
			g.mergeAndPoll(t, "m1", time.Minute)
			l := line(StatusText(g.home, map[string]*services.Service{"svc": g.s}, ""), "svc")
			if !strings.Contains(l, tc.want) {
				t.Fatalf("status line lacks %q: %q", tc.want, l)
			}
		})
	}
}
