package deploy

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// test:keeper-busy-wait-survives-restart (D-213): the busy wait's start is
// kept on disk with the pending record, so a keeper re-exec mid-wait does not
// restart the busy clock; the deploy proceeds at busy_max after the FIRST
// busy moment, before the drop limit (busy_max + one retry) can fire.
func TestKeeperBusyWaitSurvivesRestart(t *testing.T) {
	t.Parallel()
	r, s := busyRig(t, "sh", "-c", "exit 75")
	k, _ := newKeeper(r, s)
	ctx := context.Background()
	head := r.commit("ok")
	_ = Enqueue(r.home, Request{ID: "m1", Repo: "acme/app", Files: []string{"main.go"}})
	if err := k.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if CurrentSHA(s) != "" {
		t.Fatal("deployed while busy")
	}
	r.clk.Advance(12 * time.Minute)
	// The keeper re-execs: a fresh Deployer and Keeper over the same home.
	dep := &Deployer{Home: r.dep.Home, Clock: r.dep.Clock, Sup: r.dep.Sup, Fetch: r.dep.Fetch,
		Mise: r.dep.Mise, Wait: r.dep.Wait, Probes: r.dep.Probes, Check: r.dep.Check}
	r.dep = dep
	k2, o := newKeeper(r, s)
	k2.loadPending([]*services.Service{s})
	r.clk.Advance(48 * time.Minute) // 60m after the first busy moment
	if err := k2.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if CurrentSHA(s) != head || !strings.Contains(told(o), "忙了 1 小时，按上限照常部署") {
		t.Fatalf("not deployed at busy_max after a restart (current %q): %q", CurrentSHA(s), told(o))
	}
	if _, ok := readPending(s); ok {
		t.Fatal("pending record outlived the deploy")
	}
}

// test:keeper-busy-wait-cleared-on-drop (D-213): dropping a pending deploy
// forgets its busy start, so a later deploy begins a fresh wait.
func TestKeeperBusyWaitClearedOnDrop(t *testing.T) {
	t.Parallel()
	r, s := busyRig(t, "sh", "-c", "exit 75")
	k, _ := newKeeper(r, s)
	r.commit("ok")
	_ = Enqueue(r.home, Request{ID: "m1", Repo: "acme/app", Files: []string{"main.go"}})
	if err := k.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if k.Dep.busyWaits["svc"] == nil {
		t.Fatal("no busy wait recorded while busy")
	}
	k.dropPending("svc", s)
	if k.Dep.busyWaits["svc"] != nil {
		t.Fatal("busy start survived the drop")
	}
	if _, ok := readPending(s); ok {
		t.Fatal("pending record survived the drop")
	}
}
