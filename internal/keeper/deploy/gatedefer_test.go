package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// gateRig is a service deployed once, with a keeper that merges into it.
type gateRig struct {
	*rig
	s     *services.Service
	k     *Keeper
	o     *fakeOwner
	first string
}

func newGateRig(t *testing.T) *gateRig {
	t.Helper()
	g := &gateRig{rig: newRig(t)}
	g.s = g.service("svc", nil)
	g.k, g.o = newKeeper(g.rig, g.s)
	g.k.Log = g.k.Out.Log // the log-only line: notices.log, not the owner's chat
	g.first = g.commit("ok")
	g.mergeAndPoll(t, "m0", 0)
	if CurrentSHA(g.s) != g.first {
		t.Fatalf("first deploy: current %s", CurrentSHA(g.s))
	}
	return g
}

// mergeAndPoll lands a new commit (unless id is "") and runs one keeper poll after adv.
func (g *gateRig) mergeAndPoll(t *testing.T, id string, adv time.Duration) string {
	t.Helper()
	var sha string
	if id != "m0" && id != "" {
		g.n++
		sha = g.commit("ok", "f"+id+".go")
	}
	g.clk.Advance(adv)
	if id != "" {
		_ = Enqueue(g.home, Request{ID: id, Repo: "acme/app", Files: []string{"main.go"}})
	}
	if err := g.k.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	return sha
}

func (g *gateRig) noticesLog() string {
	b, _ := os.ReadFile(filepath.Join(g.home, "keeper", "notices.log"))
	return string(b)
}

func (g *gateRig) fillCap() {
	for i := range MaxPerHour {
		record(g.s, Result{Service: "svc", Result: ResultOK, To: string(rune('a' + i))}, g.clk.Now(), g.clk.Now())
	}
}

// test:keeper-deploy-cap-defers-and-retries (D-625): an automatic deploy refused
// by the hourly cap is logged once in notices.log (with when it retries, nothing
// to the owner's chat) and, once the hour has passed, a poll deploys the head
// without any new merge.
func TestKeeperDeployCapDefersAndRetries(t *testing.T) {
	t.Parallel()
	g := newGateRig(t)
	g.fillCap()
	head := g.mergeAndPoll(t, "m1", time.Minute)
	if CurrentSHA(g.s) == head {
		t.Fatal("deployed over the hourly cap")
	}
	for range 5 { // ticks inside the hour: still refused, not logged again
		g.mergeAndPoll(t, "", time.Minute)
	}
	log := g.noticesLog()
	if n := strings.Count(log, "每小时最多"); n != 1 || !strings.Contains(log, "重试") {
		t.Fatalf("want one refusal line saying when it retries, got %d:\n%s", n, log)
	}
	if strings.Contains(told(g.o), "每小时最多") {
		t.Fatalf("the refusal went to the owner's chat: %q", told(g.o))
	}
	g.mergeAndPoll(t, "", 61*time.Minute)
	if CurrentSHA(g.s) != head {
		t.Fatalf("pending head not deployed once the cap opened: current %s want %s\n%s", CurrentSHA(g.s), head, g.noticesLog())
	}
}

// test:keeper-deploy-min-interval-coalesces (D-625): merges inside the minimum
// interval between automatic deploys are not deployed one by one; when it ends
// one deploy takes the latest head. A manual deploy ignores the interval.
func TestKeeperDeployMinIntervalCoalesces(t *testing.T) {
	t.Parallel()
	g := newGateRig(t)
	builds := g.builds()
	g.mergeAndPoll(t, "m1", 5*time.Minute)
	g.mergeAndPoll(t, "m2", 5*time.Minute)
	head := g.mergeAndPoll(t, "m3", 5*time.Minute)
	if CurrentSHA(g.s) != g.first || g.builds() != builds {
		t.Fatalf("deployed inside the interval: current %s builds %d->%d", CurrentSHA(g.s), builds, g.builds())
	}
	if n := strings.Count(g.noticesLog(), "最小间隔"); n < 1 || n > 3 {
		t.Fatalf("refusals not logged (once per merge at most), got %d:\n%s", n, g.noticesLog())
	}
	g.mergeAndPoll(t, "", 16*time.Minute) // 31m after the first deploy
	if CurrentSHA(g.s) != head || g.builds() != builds+1 {
		t.Fatalf("current %s want %s, builds %d want %d", CurrentSHA(g.s), head, g.builds(), builds+1)
	}
	if n := len(Records(g.s)); n != 2 {
		t.Fatalf("%d deploy records, want 2 (first + one coalesced)", n)
	}
	// manual bypasses the interval
	manual := g.commit("ok", "manual.go")
	if res := one(t, g.dep.Deploy(context.Background(), []*services.Service{g.s}, "", true)); res.Result != ResultOK || CurrentSHA(g.s) != manual {
		t.Fatalf("manual deploy inside the interval: %+v", res)
	}
}

// test:keeper-deploy-cooldown-defers-and-retries (D-625): the cooldown after a
// failed deploy is not forgotten either: logged once, deployed when it ends.
func TestKeeperDeployCooldownDefersAndRetries(t *testing.T) {
	t.Parallel()
	g := newGateRig(t)
	g.dep.cooldown["svc"] = g.clk.Now().Add(40 * time.Minute)
	head := g.mergeAndPoll(t, "m1", time.Minute)
	g.mergeAndPoll(t, "", time.Minute)
	if n := strings.Count(g.noticesLog(), "冷却"); n != 1 || CurrentSHA(g.s) == head {
		t.Fatalf("cooldown refusal logged %d times, current %s:\n%s", n, CurrentSHA(g.s), g.noticesLog())
	}
	g.mergeAndPoll(t, "", 41*time.Minute)
	if CurrentSHA(g.s) != head {
		t.Fatalf("not deployed after the cooldown: current %s want %s", CurrentSHA(g.s), head)
	}
}

// test:keeper-deploy-owner-stop-not-retried (D-625): a service the owner
// stopped stays a permanent refusal: nothing is waiting afterwards.
func TestKeeperDeployOwnerStopNotRetried(t *testing.T) {
	t.Parallel()
	g := newGateRig(t)
	if err := os.WriteFile(Spec(g.s).StoppedMarker(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	g.mergeAndPoll(t, "m1", time.Minute)
	if _, ok := readPending(g.s); ok || len(g.k.pend) != 0 {
		t.Fatal("an owner-stopped service is waiting for a retry")
	}
}
