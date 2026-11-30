package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// foremanScript is a stand-in for the foreman binary: `status` reports the
// sessions found in $KEEPER_SERVICE_DIR/sessions and is healthy only in mode
// ok; `version` is the selfcheck; `daemon` just runs.
func foremanScript(mode string) string {
	return `#!/bin/sh
case "$1" in
version) [ "` + mode + `" != nocheck ] ;;
status)
  n=0; [ -r "$KEEPER_SERVICE_DIR/sessions" ] && n=$(cat "$KEEPER_SERVICE_DIR/sessions")
  echo "sessions ($n running)"
  [ "` + mode + `" = ok ] ;;
daemon) exec sleep 3600 ;;
esac
`
}

func commitForeman(r *rig, mode string) string {
	r.t.Helper()
	r.n++
	if err := os.WriteFile(filepath.Join(r.remote, "foreman"), []byte(foremanScript(mode)+"# "+strconv.Itoa(r.n)+"\n"), 0o755); err != nil {
		r.t.Fatal(err)
	}
	runGit(r.t, r.remote, "add", "-A")
	runGit(r.t, r.remote, "commit", "-q", "-m", "foreman "+mode)
	return runGit(r.t, r.remote, "rev-parse", "HEAD")
}

func TestSelfupdateRollback(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	runGit(t, r.remote, "checkout", "-q", "-b", SelfRef)
	s := Self(r.home, "acme/foreman")
	s.Build = []string{"sh", "-c", "mkdir -p bin && cp foreman bin/foreman && chmod +x bin/foreman"}
	SelfHooks(r.dep, s)
	t.Cleanup(func() { r.sup.Stop(s.Name, 0) })
	ctx := context.Background()

	v1 := commitForeman(r, "ok")
	if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", true)); res.Result != ResultOK || res.To != v1 {
		t.Fatalf("first deploy: %+v", res)
	}

	// Sessions are running: the switch waits until status reports none.
	sessions := filepath.Join(s.Dir, "sessions")
	if err := os.WriteFile(sessions, []byte("2"), 0o600); err != nil {
		t.Fatal(err)
	}
	v2 := commitForeman(r, "ok")
	var currentWhileBusy string
	r.dep.Wait = func(context.Context, time.Duration) error {
		if currentWhileBusy == "" {
			currentWhileBusy = CurrentSHA(s)
			return os.WriteFile(sessions, []byte("0"), 0o600)
		}
		return nil
	}
	if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false)); res.Result != ResultOK || res.To != v2 {
		t.Fatalf("update with sessions running: %+v", res)
	}
	if currentWhileBusy != v1 {
		t.Fatalf("switched to %s while sessions were running", currentWhileBusy)
	}

	// The new binary starts but `foreman status` is not healthy: switch back.
	r.dep.Wait = func(context.Context, time.Duration) error { return nil }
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
	runGit(t, r.remote, "checkout", "-q", "-b", SelfRef)
	dev := commitForeman(r, "ok")
	runGit(t, r.remote, "checkout", "-q", "main")
	mainHead := commitForeman(r, "ok")
	if mainHead == dev {
		t.Fatal("fixture: branches did not diverge")
	}
	s := Self(r.home, "acme/foreman")
	s.Build = []string{"sh", "-c", "mkdir -p bin && cp foreman bin/foreman && chmod +x bin/foreman"}
	SelfHooks(r.dep, s)
	t.Cleanup(func() { r.sup.Stop(s.Name, 0) })
	res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", true))
	if res.To != dev {
		t.Fatalf("deployed %s, want the dev/v1 head %s (main is %s)", res.To, dev, mainHead)
	}
}

func TestSelfDeploysOnlyOnGreenCI(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	runGit(t, r.remote, "checkout", "-q", "-b", SelfRef)
	s := Self(r.home, "acme/foreman")
	s.Build = []string{"sh", "-c", "mkdir -p bin && cp foreman bin/foreman && chmod +x bin/foreman"}
	k, owner := newKeeper(r, s)
	SelfHooks(r.dep, s)
	t.Cleanup(func() { r.sup.Stop(s.Name, 0) })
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
