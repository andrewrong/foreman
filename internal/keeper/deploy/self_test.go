package deploy

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/testkit"
)

// foremanScript is a stand-in for the foreman binary: `version` is the
// selfcheck and `daemon` just runs. Health and drain are the fake service's
// (svc_test.go), not the binary's.
func foremanScript(mode string) string {
	return `#!/bin/sh
case "$1" in
version) [ "` + mode + `" != nocheck ] ;;
daemon) exec sleep 3600 ;;
esac
`
}

// A fresh copy of the binary can be momentarily busy for exec; the selfcheck
// retries that, but gives up on a persistent ETXTBSY and on other errors.
func TestSelfcheckRetriesTextFileBusy(t *testing.T) {
	r := newRig(t)
	busy := &os.PathError{Op: "fork/exec", Path: "bin/foreman", Err: syscall.ETXTBSY}
	calls := 0
	out, err := r.dep.retryTextBusy(context.Background(), func() ([]byte, error) {
		calls++
		if calls < 3 {
			return nil, busy
		}
		return []byte("ok"), nil
	})
	if err != nil || string(out) != "ok" || calls != 3 || r.waits != 2 {
		t.Fatalf("out=%q err=%v calls=%d waits=%d", out, err, calls, r.waits)
	}
	calls = 0
	if _, err := r.dep.retryTextBusy(context.Background(), func() ([]byte, error) { calls++; return nil, busy }); !errors.Is(err, syscall.ETXTBSY) || calls != 5 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
	calls = 0
	if _, err := r.dep.retryTextBusy(context.Background(), func() ([]byte, error) { calls++; return nil, os.ErrNotExist }); calls != 1 || err == nil {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func commitForeman(r *rig, mode string) string {
	r.t.Helper()
	r.n++
	testkit.WriteFileMode(r.t, filepath.Join(r.remote, "foreman"), foremanScript(mode)+"# "+strconv.Itoa(r.n)+"\n", 0o755)
	testkit.WriteFileMode(r.t, filepath.Join(r.remote, "mise.toml"), "[tools]\n", 0o644)
	testkit.Git(r.t, r.remote, "add", "-A")
	testkit.Git(r.t, r.remote, "commit", "-q", "-m", "foreman "+mode)
	return testkit.Git(r.t, r.remote, "rev-parse", "HEAD")
}

// test:selfupdate-rollback (D-140): foreman is deployed like any service. The
// switch waits for the service's drain to report ready, a release whose
// /health answers 503 is rolled back, and a release that fails `foreman
// version` is never switched in.
func TestSelfupdateRollback(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	testkit.Git(t, r.remote, "checkout", "-q", "-b", SelfRef)
	svc := newFakeSvc(t)
	svc.set(func(f *fakeSvc) { f.ready = true })
	s := selfOn(r, svc)
	ctx := context.Background()

	v1 := commitForeman(r, "ok")
	if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", true)); res.Result != ResultOK || res.To != v1 {
		t.Fatalf("first deploy: %+v", res)
	}

	// Work is running: the switch waits until the service says it is ready.
	svc.set(func(f *fakeSvc) { f.ready = false })
	v2 := commitForeman(r, "ok")
	var currentWhileBusy string
	r.dep.Wait = func(context.Context, time.Duration) error {
		if currentWhileBusy == "" {
			currentWhileBusy = CurrentSHA(s)
			svc.set(func(f *fakeSvc) { f.ready = true })
		}
		return nil
	}
	if res := one(t, r.deploy(ctx, []*services.Service{s}, "", false)); res.Result != ResultOK || res.To != v2 {
		t.Fatalf("update with work running: %+v", res)
	}
	if currentWhileBusy != v1 {
		t.Fatalf("switched to %s while the service was not ready", currentWhileBusy)
	}

	// The new binary starts but the service's /health says 503: switch back.
	r.dep.Wait = func(context.Context, time.Duration) error { return nil }
	svc.set(func(f *fakeSvc) { f.ready, f.healthCode = true, http.StatusServiceUnavailable })
	r.clk.Advance(MinInterval) // the minimum interval between automatic deploys (D-625)
	bad := commitForeman(r, "sick")
	res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false))
	if res.Result != ResultRolledBack || res.To != bad || CurrentSHA(s) != v2 {
		t.Fatalf("unhealthy update: %+v current %s want %s", res, CurrentSHA(s), v2)
	}
	if _, up := r.sup.Running(s.Name); !up {
		t.Fatal("foremand is not running after the rollback")
	}
	if !strings.Contains(r.notices(), "已回滚") {
		t.Fatalf("owner not told: %q", r.notices())
	}

	// A binary that fails its selfcheck is never switched in.
	svc.set(func(f *fakeSvc) { f.healthCode = http.StatusOK })
	r.clk.Advance(Cooldown + time.Minute)
	commitForeman(r, "nocheck")
	res = one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false))
	if res.Result != ResultFailed || !strings.Contains(res.Detail, "自检") || CurrentSHA(s) != v2 {
		t.Fatalf("selfcheck failure: %+v current %s", res, CurrentSHA(s))
	}
}

func TestSelfDeploysFromDevBranchNotMain(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	commitForeman(r, "ok")
	testkit.Git(t, r.remote, "checkout", "-q", "-b", SelfRef)
	dev := commitForeman(r, "ok")
	testkit.Git(t, r.remote, "checkout", "-q", "main")
	mainHead := commitForeman(r, "ok")
	if mainHead == dev {
		t.Fatal("fixture: branches did not diverge")
	}
	svc := newFakeSvc(t)
	svc.set(func(f *fakeSvc) { f.ready = true })
	s := selfOn(r, svc)
	res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", true))
	if res.To != dev {
		t.Fatalf("deployed %s, want the dev/v1 head %s (main is %s)", res.To, dev, mainHead)
	}
}

func TestSelfDeploysOnlyOnGreenCI(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	testkit.Git(t, r.remote, "checkout", "-q", "-b", SelfRef)
	svc := newFakeSvc(t)
	svc.set(func(f *fakeSvc) { f.ready = true })
	s := selfOn(r, svc)
	k, owner := newKeeper(r, s)
	ctx := context.Background()
	head := commitForeman(r, "ok")
	_ = Enqueue(r.home, Request{ID: "m1", Repo: "acme/foreman", Files: []string{"main.go"}})
	poll := func() {
		t.Helper()
		if err := k.Poll(ctx); err != nil {
			t.Fatal(err)
		}
	}

	for _, state := range []string{"pending", "failed", "none"} {
		owner.set(func() { owner.ci = state })
		poll()
		r.clk.Advance(RetryEvery)
		poll()
		if CurrentSHA(s) != "" || r.builds() != 0 {
			t.Fatalf("deployed a commit whose CI is %s", state)
		}
	}
	owner.set(func() { owner.ci = "green" })
	poll() // the retry is not due yet
	if CurrentSHA(s) != "" {
		t.Fatal("retried before the retry interval")
	}
	r.clk.Advance(RetryEvery)
	poll()
	if CurrentSHA(s) != head {
		t.Fatalf("current %q after CI turned green, want %s", CurrentSHA(s), head)
	}

	// An unreachable CI answer is "unknown": not deployed either.
	r.clk.Advance(MinInterval) // the minimum interval between automatic deploys (D-625)
	next := commitForeman(r, "ok")
	owner.set(func() { owner.down = true })
	_ = Enqueue(r.home, Request{ID: "m2", Repo: "acme/foreman", Files: []string{"main.go"}})
	poll()
	r.clk.Advance(RetryEvery)
	poll()
	if CurrentSHA(s) == next {
		t.Fatal("deployed with CI state unknown")
	}
	owner.set(func() { owner.down = false })
	r.clk.Advance(RetryEvery)
	poll()
	if CurrentSHA(s) != next {
		t.Fatalf("not deployed once CI could be read (current %q)", CurrentSHA(s))
	}

	// The owner's own deploy is not gated.
	owner.set(func() { owner.ci = "failed" })
	manual := commitForeman(r, "ok")
	_ = Enqueue(r.home, Request{Service: "foreman", Manual: true})
	poll()
	if CurrentSHA(s) != manual {
		t.Fatalf("manual deploy blocked by the gate (current %q)", CurrentSHA(s))
	}
}
