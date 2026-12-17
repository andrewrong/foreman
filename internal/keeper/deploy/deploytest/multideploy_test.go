package deploytest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// test:keeper-deploys-services-of-one-request (D-498): one inbox request that
// names several services deploys all of them at the requested commit with a
// single shared build; an undeclared name deploys nothing and is announced.
func TestKeeperDeploysServicesOfOneRequest(t *testing.T) {
	t.Parallel()
	r := New(t)
	shared := func(s *services.Service) { s.ShareBuild, s.Deploy = true, "owner" }
	a, b := r.Service("a", shared), r.Service("b", shared)
	m := map[string]*services.Service{"a": a, "b": b}
	var notices []string
	k := &deploy.Keeper{Home: r.Home, Clock: r.Clk, Dep: r.Dep, Sup: r.Sup,
		Services: func() (map[string]*services.Service, error) { return m, nil },
		Notify:   func(s string) { notices = append(notices, s) }}
	poll := func(names ...string) {
		t.Helper()
		if err := deploy.Enqueue(r.Home, deploy.Request{Services: names, Manual: true}); err != nil {
			t.Fatal(err)
		}
		if err := k.Poll(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	sha := r.Commit("ok")
	poll("a", "b")
	for _, s := range []*services.Service{a, b} {
		if deploy.CurrentSHA(s) != sha {
			t.Errorf("%s current %q, want %s", s.Name, deploy.CurrentSHA(s), sha)
		}
		if _, err := os.Stat(filepath.Join(s.Dir, "current", "bin", "app")); err != nil {
			t.Errorf("%s has no artifact: %v", s.Name, err)
		}
	}
	if n := r.Builds(); n != 1 {
		t.Errorf("one request for two shared-build services built %d times, want once", n)
	}

	sha2 := r.Commit("two")
	poll("a", "nope")
	if deploy.CurrentSHA(a) == sha2 {
		t.Error("a request naming an undeclared service must deploy nothing")
	}
	if !strings.Contains(strings.Join(notices, "\n"), "nope") {
		t.Errorf("the undeclared service was not announced: %q", notices)
	}
}
