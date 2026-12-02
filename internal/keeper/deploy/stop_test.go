package deploy

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// test:stop-start-service-through-keeper (D-208): stop and start requests in
// the inbox stop the real process group and write the owner's marker, reconcile
// leaves the stopped service down, and start brings it back; foremand is
// refused and its process is left alone.
func TestStopStartServiceThroughKeeper(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", func(s *services.Service) { s.Boot = true })
	r.commit("ok")
	ctx := context.Background()
	if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", true)); res.Result != ResultOK {
		t.Fatalf("deploy: %+v", res)
	}
	k, owner := newKeeper(r, s)
	pid0, up := r.sup.Running(s.Name)
	if !up {
		t.Fatal("service not running after deploy")
	}
	poll := func(req Request) {
		t.Helper()
		if err := Enqueue(r.home, req); err != nil {
			t.Fatal(err)
		}
		if err := k.Poll(ctx); err != nil {
			t.Fatal(err)
		}
	}
	poll(Request{Service: s.Name, Manual: true, Stop: true})
	if _, up := r.sup.Running(s.Name); up {
		t.Fatal("service still running after stop")
	}
	if _, err := os.Stat(Spec(s).StoppedMarker()); err != nil {
		t.Fatalf("stop marker: %v", err)
	}
	if err := k.Poll(ctx); err != nil { // reconcile must not revive it
		t.Fatal(err)
	}
	if _, up := r.sup.Running(s.Name); up {
		t.Fatal("reconcile revived an owner-stopped service")
	}
	if st := StatusText(r.home, map[string]*services.Service{s.Name: s}); !strings.Contains(st, "已停止（owner）") {
		t.Fatalf("status: %q", st)
	}
	poll(Request{Service: s.Name, Manual: true, Start: true})
	pid1, up := r.sup.Running(s.Name)
	if !up || pid1 == pid0 {
		t.Fatalf("start did not bring the service back (up %v, pid %d, was %d)", up, pid1, pid0)
	}
	if _, err := os.Stat(Spec(s).StoppedMarker()); !os.IsNotExist(err) {
		t.Fatalf("marker left after start: %v", err)
	}
	if n := strings.Join(owner.notices, "\n"); !strings.Contains(n, "已停止（owner）") || !strings.Contains(n, "已启动") {
		t.Fatalf("owner notices: %q", n)
	}
}

// test:stop-refuses-foreman (D-208): foremand cannot be stopped, by the
// command or by a request that reaches the keeper.
func TestStopRefusesForeman(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	self := r.service(SelfName, nil)
	k, owner := newKeeper(r, self)
	if err := Enqueue(r.home, Request{Service: SelfName, Manual: true, Stop: true}); err != nil {
		t.Fatal(err)
	}
	if err := k.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(Spec(self).StoppedMarker()); !os.IsNotExist(err) {
		t.Fatalf("marker written for foreman: %v", err)
	}
	if n := strings.Join(owner.notices, "\n"); !strings.Contains(n, "不能停止") {
		t.Fatalf("owner notices: %q", n)
	}
}
