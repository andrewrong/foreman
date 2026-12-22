package deploy

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:keeper-retries-pending-while-self-drains (D-292): foreman's own restart
// waits for its service to drain across polls instead of inside one. While it
// drains, another service's pending deploy whose CI turned green is deployed by
// the very Poll that issued the drain; the drained service is replaced only
// after it reports ready, and is resumed then. No re-exec meanwhile (D-574).
func TestKeeperRetriesPendingWhileSelfDrains(t *testing.T) {
	t.Parallel()
	r, self, svc, v1 := drainRig(t)
	testkit.Git(t, r.remote, "checkout", "-q", "-b", "side")
	side := r.commit("ok")
	testkit.Git(t, r.remote, "checkout", "-q", SelfRef)
	app := r.service("app", func(s *services.Service) { s.Ref = "side" })
	k, owner := newKeeper(r, self, app)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// A wait inside the keeper loop is the defect: give up on it instead of hanging.
	var waited int // waits of BusyEvery are the drain poll; the settle after a switch waits SettleEvery
	r.dep.Wait = func(_ context.Context, d time.Duration) error {
		r.clk.Advance(d)
		if d != BusyEvery {
			return nil
		}
		waited++
		if waited > 5 {
			cancel()
			return ctx.Err()
		}
		return nil
	}

	// app's merge is seen while its CI is pending: it waits.
	owner.set(func() { owner.ci = "pending" })
	if err := Enqueue(r.home, Request{ID: "r1", Repo: "acme/app", Files: []string{"main.go"}}); err != nil {
		t.Fatal(err)
	}
	if err := k.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if CurrentSHA(app) != "" || k.pend["app"] == nil {
		t.Fatalf("app deployed with CI pending (current %q) or not waiting (%v)", CurrentSHA(app), k.pend["app"])
	}

	// CI turns green and the owner asks foreman to restart; its service is busy.
	owner.set(func() { owner.ci = "green" })
	r.clk.Advance(2 * RetryEvery)
	pid0, _ := r.sup.Running(self.Name)
	var execed []string // a new release became current: no re-exec while a switch waits (D-574)
	testkit.WriteFileMode(t, fakeSelf(t, k, &execed), "version two", 0o755)
	if err := Enqueue(r.home, Request{Service: self.Name, Manual: true, Restart: true}); err != nil {
		t.Fatal(err)
	}
	if err := k.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if got := CurrentSHA(app); got != side {
		t.Fatalf("app current %q, want %q: the retry did not run in the poll that started the self drain", got, side)
	}
	if _, up := r.sup.Running(app.Name); !up {
		t.Fatal("app is not running after its deploy")
	}
	if k.pend["app"] != nil {
		t.Fatal("app still pending after it was deployed")
	}
	if last := Records(app); len(last) == 0 || last[len(last)-1].Result != ResultOK {
		t.Fatalf("app records: %+v", last)
	}
	if pid, _ := r.sup.Running(self.Name); pid != pid0 {
		t.Fatalf("foreman replaced while its service was still draining (pid %d, was %d)", pid, pid0)
	}
	if drains, resumes, draining := svc.counts(); drains != 1 || resumes != 0 || !draining || len(execed) != 0 {
		t.Fatalf("while draining: drains %d resumes %d draining %v, re-executed %v", drains, resumes, draining, execed)
	}

	// The service finishes its work: the next poll restarts foreman and resumes it.
	svc.set(func(f *fakeSvc) { f.ready = true })
	r.clk.Advance(BusyEvery)
	if err := k.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if pid, up := r.sup.Running(self.Name); !up || pid == pid0 || len(execed) != 1 {
		t.Fatalf("foreman not restarted once ready (up %v, pid %d, was %d) or not re-executed once the switch was done (%v)", up, pid, pid0, execed)
	}
	if CurrentSHA(self) != v1 {
		t.Fatalf("a restart keeps the version: %s, want %s", CurrentSHA(self), v1)
	}
	if drains, resumes, draining := svc.counts(); drains != 1 || resumes != 1 || draining {
		t.Fatalf("after: drains %d resumes %d draining %v", drains, resumes, draining)
	}
	if n := strings.Join(owner.notices, "\n"); !strings.Contains(n, "已重启") {
		t.Fatalf("owner notices: %q", n)
	}
	if waited != 0 {
		t.Fatalf("the keeper loop waited %d times for the drain", waited)
	}
}

// deploy is Deploy for a test that drives a drain by hand: a switch that waits
// for its service is finished the way keeper polls do, each round being the
// test's Wait hook (it changes the service or advances the clock) and Advance.
func (r *rig) deploy(ctx context.Context, svcs []*services.Service, sha string, manual bool) []Result {
	r.t.Helper()
	rs := r.dep.Deploy(ctx, svcs, sha, manual)
	for i := 0; len(rs) == 1 && rs[0].Result == ResultDraining; i++ {
		if i > 500 {
			r.t.Fatal("the drain never finished")
		}
		_ = r.dep.Wait(ctx, BusyEvery)
		if fin := r.dep.Advance(ctx); len(fin) == 1 {
			rs = fin
		}
	}
	return rs
}

// restart is Restart finished the same way; the outcome is the record it left.
func (r *rig) restart(ctx context.Context, s *services.Service) Result {
	r.t.Helper()
	res := r.dep.Restart(ctx, s)
	for i := 0; res.Result == ResultDraining; i++ {
		if i > 500 {
			r.t.Fatal("the drain never finished")
		}
		_ = r.dep.Wait(ctx, BusyEvery)
		r.dep.Advance(ctx)
		if r.dep.parked[s.Name] == nil {
			recs := Records(s)
			res = Result{Service: s.Name, Result: recs[len(recs)-1].Result}
		}
	}
	return res
}
