package deploy

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
	"github.com/andrewrong/foreman/internal/testkit"
)

// drainRig is the built-in foreman service on a rig whose first release is
// deployed, served by a fake service that is busy (it drains but is not ready).
func drainRig(t *testing.T) (*rig, *services.Service, *fakeSvc, string) {
	t.Helper()
	r := newRig(t)
	testkit.Git(t, r.remote, "checkout", "-q", "-b", SelfRef)
	svc := newFakeSvc(t)
	s := selfOn(r, svc)
	v1 := commitForeman(r, "ok")
	svc.set(func(f *fakeSvc) { f.ready = true }) // nothing runs yet: the first deploy does not wait
	if res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", true)); res.Result != ResultOK {
		t.Fatalf("first deploy: %+v", res)
	}
	svc.set(func(f *fakeSvc) { f.ready, f.drains, f.resumes = false, 0, 0 })
	return r, s, svc, v1
}

// test:deploy-drain-over-http (D-140): a real HTTP server plays the service.
// keeper sends drain, polls while the service reports not ready, asks again
// when the service lost the drain (it restarted), takes an erroring poll for
// "not ready", and switches only when the service says draining and ready.
func TestDeployDrainOverHttp(t *testing.T) {
	t.Parallel()
	r, s, svc, v1 := drainRig(t)
	v2 := commitForeman(r, "ok")
	svc.set(func(f *fakeSvc) { f.waitingOn = []string{"coder run r1"} })
	var polls int
	var switched []string // current on every wait before the service is ready
	r.dep.Wait = func(context.Context, time.Duration) error {
		polls++
		if polls <= 3 {
			switched = append(switched, CurrentSHA(s))
		}
		switch polls {
		case 1:
			svc.set(func(f *fakeSvc) { f.draining = false }) // the service restarted and forgot
		case 2:
			svc.set(func(f *fakeSvc) { f.getErrors = 1 }) // a poll that fails
		case 3:
			svc.set(func(f *fakeSvc) { f.ready = true })
		}
		return nil
	}
	res := one(t, r.deploy(context.Background(), []*services.Service{s}, "", false))
	if res.Result != ResultOK || res.To != v2 {
		t.Fatalf("deploy: %+v", res)
	}
	for i, cur := range switched {
		if cur != v1 {
			t.Fatalf("poll %d: current is %s, the switch happened before the service was ready", i+1, cur)
		}
	}
	drains, resumes, draining := svc.counts()
	if drains != 2 || resumes != 1 || draining {
		t.Fatalf("drains %d (want 2: first, and again after the restart), resumes %d (want 1), still draining %v", drains, resumes, draining)
	}
	if want := int((DrainMax + drainSlack) / time.Second); svc.ttl != want {
		t.Fatalf("drain ttl %d, want %d so the service lifts it itself if keeper dies", svc.ttl, want)
	}
}

// test:deploy-drain-builds-then-drains (D-140): checkout, build and selfcheck
// run while the service works, before any drain is sent.
func TestDeployDrainBuildsThenDrains(t *testing.T) {
	t.Parallel()
	r, s, svc, _ := drainRig(t)
	v2 := commitForeman(r, "ok")
	var drainsAtGate, drainsAtCheck int
	r.dep.Gate = func(context.Context, *services.Service, string) (bool, string) {
		drainsAtGate, _, _ = svc.counts()
		return true, ""
	}
	r.dep.Check[s.Name] = func(_ context.Context, release string) error {
		drainsAtCheck, _, _ = svc.counts()
		if _, err := os.Stat(filepath.Join(release, "bin", "foreman")); err != nil {
			t.Errorf("selfcheck of an unbuilt release: %v", err)
		}
		return nil
	}
	svc.set(func(f *fakeSvc) { f.ready = true })
	if res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", false)); res.Result != ResultOK || res.To != v2 {
		t.Fatalf("deploy: %+v", res)
	}
	if drainsAtGate != 0 || drainsAtCheck != 0 {
		t.Fatalf("drained before the build and selfcheck were done: %d, %d", drainsAtGate, drainsAtCheck)
	}
	if drains, resumes, _ := svc.counts(); drains != 1 || resumes != 1 {
		t.Fatalf("drains %d resumes %d", drains, resumes)
	}
}

// test:deploy-drain-resumed-without-switch (D-140): a release that fails its
// selfcheck never drains the service; one that is switched in and rolled back
// leaves it resumed.
func TestDeployDrainResumedWithoutSwitch(t *testing.T) {
	t.Parallel()
	r, s, svc, v1 := drainRig(t)
	ctx := context.Background()
	svc.set(func(f *fakeSvc) { f.ready = true })
	_ = commitForeman(r, "nocheck")
	if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false)); res.Result != ResultFailed || !strings.Contains(res.Detail, "自检") {
		t.Fatalf("selfcheck failure: %+v", res)
	}
	if drains, resumes, _ := svc.counts(); drains != 0 || resumes != 0 {
		t.Fatalf("a release that failed its selfcheck touched the service: drains %d resumes %d", drains, resumes)
	}

	_ = commitForeman(r, "sick")
	svc.set(func(f *fakeSvc) { f.healthCode = http.StatusServiceUnavailable })
	if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false)); res.Result != ResultRolledBack || CurrentSHA(s) != v1 {
		t.Fatalf("unhealthy update: %+v current %s", res, CurrentSHA(s))
	}
	if drains, resumes, draining := svc.counts(); drains != 1 || resumes != 1 || draining {
		t.Fatalf("after the rollback: drains %d resumes %d draining %v", drains, resumes, draining)
	}
}

// test:deploy-switches-at-drain-deadline (D-255): a service that never gets
// ready no longer holds the deploy: at the deadline (minutes, not hours) keeper
// switches to the new version anyway, tells the owner, and resumes the service.
func TestDeploySwitchesAtDrainDeadline(t *testing.T) {
	t.Parallel()
	r, s, svc, _ := drainRig(t)
	v2 := commitForeman(r, "ok")
	start := r.clk.Now()
	r.dep.Wait = func(_ context.Context, d time.Duration) error {
		if CurrentSHA(s) == v2 && r.clk.Now().Sub(start) < DrainMax {
			t.Error("switched before the deadline")
		}
		if _, _, draining := svc.counts(); !draining {
			t.Error("service not draining while keeper waits")
		}
		r.clk.Advance(d)
		return nil
	}
	res := one(t, r.deploy(context.Background(), []*services.Service{s}, "", false))
	if res.Result != ResultOK || res.To != v2 || CurrentSHA(s) != v2 {
		t.Fatalf("result %+v current %s, want the new version %s", res, CurrentSHA(s), v2)
	}
	if got := r.clk.Now().Sub(start); got < DrainMax || got > DrainMax+BusyEvery || got > 30*time.Minute {
		t.Fatalf("switched after %s, want about %s and under half an hour", got, DrainMax)
	}
	if _, resumes, draining := svc.counts(); resumes != 1 || draining {
		t.Fatalf("resumes %d, draining %v after the switch", resumes, draining)
	}
	if n := r.notices(); !strings.Contains(n, "强制切换") {
		t.Fatalf("owner notice: %q", n)
	}
}

// test:keeper-resumes-drained-on-start (D-140): a service left draining by a
// keeper that died is resumed when the next keeper starts.
func TestKeeperResumesDrainedOnStart(t *testing.T) {
	t.Parallel()
	r, s, svc, _ := drainRig(t)
	svc.set(func(f *fakeSvc) { f.draining = true })
	// The next keeper is a new process: its own supervisor adopts foremand.
	sup := &supervise.Supervisor{Clock: r.clk, Pause: func(time.Duration) {}}
	r.sup, r.dep.Sup = sup, sup
	k, _ := newKeeper(r, s)
	k.Sup = sup
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := k.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, resumes, draining := svc.counts(); resumes != 1 || draining {
		t.Fatalf("resumes %d, still draining %v after the keeper started", resumes, draining)
	}
}

// test:keeper-health-is-status-code (D-140): the deploy settles on the status
// code of the service's /health alone; the body means nothing to keeper.
func TestKeeperHealthIsStatusCode(t *testing.T) {
	t.Parallel()
	r, s, svc, v1 := drainRig(t)
	ctx := context.Background()
	svc.set(func(f *fakeSvc) { f.ready = true; f.healthBody = "not json, says nothing" })
	v2 := commitForeman(r, "ok")
	if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false)); res.Result != ResultOK || res.To != v2 {
		t.Fatalf("200 with an unreadable body must be healthy: %+v", res)
	}
	svc.set(func(f *fakeSvc) { f.healthCode, f.healthBody = http.StatusServiceUnavailable, `{"ok":true}` })
	r.clk.Advance(MinInterval) // the minimum interval between automatic deploys (D-625)
	commitForeman(r, "ok")
	if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false)); res.Result != ResultRolledBack || CurrentSHA(s) != v2 {
		t.Fatalf("503 with ok:true in the body must be unhealthy: %+v current %s (v1 %s)", res, CurrentSHA(s), v1)
	}
}
