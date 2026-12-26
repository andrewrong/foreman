package deploy

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// test:deploy-window-text-shows-zone-and-local-open (D-437): the live case of
// 2026-12-14: window 16:30-09:00 in New York, host at +08:00, 23:50 local is
// 10:50 in New York, outside. The deferral reason, as `foreman status` shows
// it, names the zone and when the window next opens in local time.
func TestDeployWindowTextShowsZoneAndLocalOpen(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", func(s *services.Service) {
		s.DeployPaths, s.DeployWindow, s.DeployZone = []string{"src/"}, "16:30-09:00", "America/New_York"
	})
	m := map[string]*services.Service{"svc": s}
	r.commit("ok")
	if res := one(t, r.dep.Deploy(context.Background(), m2list(m), "", true)); res.Result != ResultOK {
		t.Fatalf("first deploy: %+v", res)
	}
	r.commit("ok", "src/x.go")
	k, _ := newKeeper(r, s)
	local := time.FixedZone("+08", 8*3600)
	clk := clock.NewFake(time.Date(2026, 12, 14, 23, 50, 0, 0, local))
	r.dep.Clock, k.Clock = clk, clk
	if err := Enqueue(r.home, Request{ID: "m1", Repo: "acme/app", Files: []string{"src/x.go"}}); err != nil {
		t.Fatal(err)
	}
	if err := k.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	const want = "不在部署窗口（16:30-09:00 America/New_York，本地 05:30 开）"
	if l := line(StatusText(r.home, m, ""), "svc"); !strings.Contains(l, "部署等待中："+want) {
		t.Fatalf("status line lacks %q: %q", want, l)
	}
}
