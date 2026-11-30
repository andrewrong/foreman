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

// drainRig is a foreman self service on a rig whose first release is
// deployed and which has two sessions running.
func drainRig(t *testing.T) (*rig, *services.Service, string) {
	t.Helper()
	r := newRig(t)
	runGit(t, r.remote, "checkout", "-q", "-b", SelfRef)
	s := Self(r.home, "acme/foreman")
	s.Build = []string{"sh", "-c", "mkdir -p bin && cp foreman bin/foreman && chmod +x bin/foreman"}
	SelfHooks(r.dep, s)
	t.Cleanup(func() { r.sup.Stop(s.Name, 0) })
	v1 := commitForeman(r, "ok")
	if res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", true)); res.Result != ResultOK {
		t.Fatalf("first deploy: %+v", res)
	}
	sessions := filepath.Join(s.Dir, "sessions")
	if err := os.WriteFile(sessions, []byte("2"), 0o600); err != nil {
		t.Fatal(err)
	}
	return r, s, v1
}

func markerExists(r *rig) bool {
	_, err := os.Stat(DrainPath(r.home))
	return err == nil
}

// test:deploy-drain-builds-then-drains (D-139): checkout, build and selfcheck
// run while sessions are busy and without a marker; only then the marker is
// written (target sha, deadline DrainMax away), and keeper switches once the
// sessions are gone and removes the marker after the settle.
func TestDeployDrainBuildsThenDrains(t *testing.T) {
	t.Parallel()
	r, s, v1 := drainRig(t)
	ctx := context.Background()
	v2 := commitForeman(r, "ok")
	var seen Drain
	var current string
	var built bool
	r.dep.Wait = func(context.Context, time.Duration) error {
		if current != "" {
			return nil
		}
		current = CurrentSHA(s)
		_, err := os.Stat(filepath.Join(s.Dir, "releases", v2, "bin", "foreman"))
		built = err == nil
		seen, _ = ReadDrain(r.home)
		return os.WriteFile(filepath.Join(s.Dir, "sessions"), []byte("0"), 0o600)
	}
	res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false))
	if res.Result != ResultOK || res.To != v2 {
		t.Fatalf("deploy: %+v", res)
	}
	if !built || current != v1 {
		t.Fatalf("while busy: built %v, current %s (want the release built and %s still current)", built, current, v1)
	}
	if seen.SHA != v2 || seen.Service != SelfName || !seen.Deadline.Equal(r.clk.Now().Add(DrainMax)) {
		t.Fatalf("marker while waiting: %+v", seen)
	}
	if markerExists(r) {
		t.Fatal("marker left after the switch settled")
	}
}

// test:deploy-drain-cleared-without-switch (D-139): a release that fails its
// selfcheck never drains; one that is switched in and rolled back leaves no
// marker either.
func TestDeployDrainClearedWithoutSwitch(t *testing.T) {
	t.Parallel()
	r, s, v1 := drainRig(t)
	ctx := context.Background()
	waits := 0
	r.dep.Wait = func(context.Context, time.Duration) error { waits++; return nil }
	_ = commitForeman(r, "nocheck")
	if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false)); res.Result != ResultFailed || !strings.Contains(res.Detail, "自检") {
		t.Fatalf("selfcheck failure: %+v", res)
	}
	if waits != 0 || markerExists(r) {
		t.Fatalf("a release that failed its selfcheck drained: waits %d, marker %v", waits, markerExists(r))
	}

	_ = commitForeman(r, "sick")
	r.dep.Wait = func(context.Context, time.Duration) error {
		_ = os.WriteFile(filepath.Join(s.Dir, "sessions"), []byte("0"), 0o600)
		return nil
	}
	if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false)); res.Result != ResultRolledBack || CurrentSHA(s) != v1 {
		t.Fatalf("unhealthy update: %+v current %s", res, CurrentSHA(s))
	}
	if markerExists(r) {
		t.Fatal("marker left after a rollback")
	}
}

// test:deploy-drain-gives-up-at-deadline (D-139): sessions that never end
// make keeper give up at the deadline, lift the drain, tell the owner and
// leave the running version alone.
func TestDeployDrainGivesUpAtDeadline(t *testing.T) {
	t.Parallel()
	r, s, v1 := drainRig(t)
	commitForeman(r, "ok")
	start := r.clk.Now()
	waits := 0
	r.dep.Wait = func(_ context.Context, d time.Duration) error {
		waits++
		if !markerExists(r) {
			t.Error("no marker while waiting")
		}
		r.clk.Advance(d)
		return nil
	}
	res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", false))
	if res.Result != ResultFailed || res.Retry || CurrentSHA(s) != v1 {
		t.Fatalf("result %+v current %s", res, CurrentSHA(s))
	}
	if got := r.clk.Now().Sub(start); got < DrainMax || got > DrainMax+BusyEvery {
		t.Fatalf("gave up after %s, want about %s", got, DrainMax)
	}
	if markerExists(r) {
		t.Fatal("marker left after giving up")
	}
	if n := r.notices(); !strings.Contains(n, "放弃") || !strings.Contains(n, "恢复派发") {
		t.Fatalf("owner notice: %q", n)
	}
}

// test:drain-marker-expires (D-139): the marker holds before its deadline
// only; a missing or unreadable file holds nothing.
func TestDrainMarkerExpires(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	draining := Draining(r.home, r.clk)
	if draining() {
		t.Fatal("draining without a marker")
	}
	if err := WriteDrain(r.home, Drain{Service: "foreman", SHA: "abc", Deadline: r.clk.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if !draining() {
		t.Fatal("not draining before the deadline")
	}
	r.clk.Advance(time.Hour)
	if draining() {
		t.Fatal("still draining at the deadline")
	}
	if err := os.WriteFile(DrainPath(r.home), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if draining() {
		t.Fatal("an unreadable marker drains")
	}
}

// test:keeper-clears-stale-drain (D-139): a marker left by a keeper that died
// is removed when the next keeper starts.
func TestKeeperClearsStaleDrain(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	k, _ := newKeeper(r)
	if err := WriteDrain(r.home, Drain{Service: "foreman", SHA: "abc", Deadline: r.clk.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := k.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if markerExists(r) {
		t.Fatal("stale marker survived the keeper start")
	}
}

// test:status-shows-drain (D-139): `foreman status` says what keeper waits
// for and until when, and says nothing once the drain is over.
func TestStatusShowsDrain(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	dl := r.clk.Now().Add(time.Hour)
	if DrainStatus(r.home, r.clk.Now()) != "" {
		t.Fatal("drain status without a marker")
	}
	if err := WriteDrain(r.home, Drain{Service: "foreman", SHA: "0123456789abcdef", Deadline: dl}); err != nil {
		t.Fatal(err)
	}
	got := DrainStatus(r.home, r.clk.Now())
	for _, want := range []string{"排空", "01234567", dl.Local().Format("01-02 15:04")} {
		if !strings.Contains(got, want) {
			t.Errorf("status lacks %q:\n%s", want, got)
		}
	}
	if DrainStatus(r.home, dl) != "" {
		t.Fatal("drain status after the deadline")
	}
}
