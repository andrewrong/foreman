package deploy

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

func list(t *testing.T, s *services.Service) []string {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(s.Dir, "releases"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

func TestKeeperDeployRollback(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", nil)
	ctx := context.Background()
	good := r.commit("ok")
	if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", true)); res.Result != ResultOK || res.To != good {
		t.Fatalf("first deploy: %+v", res)
	}
	pidGood, running := r.sup.Running("svc")
	if !running || CurrentSHA(s) != good {
		t.Fatalf("not running the first version (running %v, current %s)", running, CurrentSHA(s))
	}

	bad := r.commit("sick")
	res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false))
	if res.Result != ResultRolledBack || res.From != good || res.To != bad {
		t.Fatalf("bad version: %+v", res)
	}
	if CurrentSHA(s) != good {
		t.Fatalf("current = %s after rollback, want %s", CurrentSHA(s), good)
	}
	if pid, up := r.sup.Running("svc"); !up || pid == pidGood {
		t.Fatalf("rolled-back service should run as a fresh process (up %v, pid %d, was %d)", up, pid, pidGood)
	}
	if !strings.Contains(r.notices(), "已回滚") {
		t.Fatalf("owner not told: %q", r.notices())
	}

	next := r.commit("ok", "n1")
	if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false)); res.Result != ResultSkipped || !strings.Contains(res.Detail, "冷却") {
		t.Fatalf("deploy during cooldown: %+v", res)
	}
	r.clk.Advance(Cooldown + time.Minute)
	if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false)); res.Result != ResultOK || res.To != next {
		t.Fatalf("deploy after cooldown: %+v", res)
	}
	var results []string
	for _, rec := range Records(s) {
		results = append(results, rec.Result)
	}
	if strings.Join(results, ",") != "ok,rolled_back,ok" {
		t.Fatalf("deploy.jsonl results = %v", results)
	}
}

func TestKeeperRollsBackWhenProcessExits(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", nil)
	ctx := context.Background()
	good := r.commit("ok")
	r.dep.Deploy(ctx, []*services.Service{s}, "", true)
	r.commit("crash")
	r.dep.Wait = func(context.Context, time.Duration) error { // spin until the crashing process is reaped
		for range 50_000_000 {
			if _, up := r.sup.Running("svc"); !up {
				return nil
			}
			runtime.Gosched()
		}
		return nil
	}
	res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false))
	if res.Result != ResultRolledBack || CurrentSHA(s) != good || !strings.Contains(res.Detail, "进程") {
		t.Fatalf("%+v current %s", res, CurrentSHA(s))
	}
}

func TestKeeperFirstDeployFailureLeavesStopped(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", nil)
	r.commit("sick")
	res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", true))
	if res.Result != ResultFailed {
		t.Fatalf("%+v", res)
	}
	if _, up := r.sup.Running("svc"); up {
		t.Fatal("a version that never settled keeps running with nothing to roll back to")
	}
}

func TestKeeperIgnoreHealthJudgesProcessOnly(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", func(s *services.Service) { s.SettleIgnoreHlth = true })
	r.commit("sick") // the probe would fail; the process stays up
	if res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", true)); res.Result != ResultOK {
		t.Fatalf("%+v", res)
	}
}

func TestKeeperBuildFailureDoesNotSwitch(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", nil)
	ctx := context.Background()
	good := r.commit("ok")
	r.dep.Deploy(ctx, []*services.Service{s}, "", true)
	r.commit("ok", "x")
	s.Build = []string{"sh", "-c", "echo boom >&2; exit 1"}
	res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false))
	if res.Result != ResultFailed || CurrentSHA(s) != good || !strings.Contains(r.notices(), "boom") {
		t.Fatalf("%+v current %s notes %q", res, CurrentSHA(s), r.notices())
	}
	if _, up := r.sup.Running("svc"); !up {
		t.Fatal("the running version was disturbed by a failed build")
	}
}

func TestKeeperWaitsWhileBusy(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	flag := filepath.Join(t.TempDir(), "idle")
	s := r.service("svc", func(s *services.Service) {
		s.BusyCheck = []string{"sh", "-c", "test -e " + flag + " || exit 75"}
	})
	r.commit("ok")
	r.dep.Wait = func(context.Context, time.Duration) error { // the first wait is when the job ends
		r.waits++
		if r.waits == 3 { // before-build wait 1, before-switch checks follow
			return os.WriteFile(flag, nil, 0o600)
		}
		return nil
	}
	res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", true))
	if res.Result != ResultOK || r.waits < 3 {
		t.Fatalf("%+v after %d waits", res, r.waits)
	}
}

func TestKeeperSkipsOwnerStoppedService(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", nil)
	r.commit("ok")
	if err := os.MkdirAll(filepath.Join(s.Dir, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Spec(s).StoppedMarker(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", false)); res.Result != ResultSkipped {
		t.Fatalf("%+v", res)
	}
	if r.builds() != 0 {
		t.Fatal("built for a stopped service")
	}
}

func TestKeeperDeployRateLimit(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", nil)
	r.commit("ok")
	for i := range MaxPerHour {
		record(s, Result{Service: "svc", Result: ResultOK, To: string(rune('a' + i))}, r.clk.Now(), r.clk.Now())
	}
	if res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", false)); res.Result != ResultSkipped || !strings.Contains(res.Detail, "每小时") {
		t.Fatalf("%+v", res)
	}
	r.clk.Advance(61 * time.Minute)
	if res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", false)); res.Result != ResultOK {
		t.Fatalf("%+v", res)
	}
}

func TestKeeperPrunesReleases(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", func(s *services.Service) { s.Keep = 2 })
	ctx := context.Background()
	var shas []string
	for i := range 6 {
		shas = append(shas, r.commit("ok", "f"+string(rune('0'+i))))
		r.clk.Advance(time.Minute)
		if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", true)); res.Result != ResultOK {
			t.Fatalf("deploy %d: %+v", i, res)
		}
	}
	got := list(t, s)
	want := map[string]bool{shas[5]: true, shas[4]: true}
	if len(got) != len(want) {
		t.Fatalf("releases = %v, want the newest 2 (%v)", got, shas[4:])
	}
	for _, g := range got {
		if !want[g] {
			t.Fatalf("releases = %v, want the newest 2", got)
		}
	}
	// A rolled-back deploy must not cost the last good version.
	r.commit("sick")
	r.dep.Deploy(ctx, []*services.Service{s}, "", true)
	if CurrentSHA(s) != shas[5] {
		t.Fatalf("current %s", CurrentSHA(s))
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "releases", shas[5], "bin", "app")); err != nil {
		t.Fatalf("current release lost: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "releases", shas[4])); err != nil {
		t.Fatalf("previous good release lost: %v", err)
	}
}

func TestKeeperSharesBuild(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.service("a", func(s *services.Service) { s.ShareBuild = true })
	b := r.service("b", func(s *services.Service) { s.ShareBuild = true })
	sha := r.commit("ok")
	for _, res := range r.dep.Deploy(context.Background(), []*services.Service{a, b}, "", true) {
		if res.Result != ResultOK || res.To != sha {
			t.Fatalf("%+v", res)
		}
	}
	if n := r.builds(); n != 1 {
		t.Fatalf("share_build services built %d times, want once", n)
	}
	for _, s := range []*services.Service{a, b} {
		if _, err := os.Stat(filepath.Join(s.Dir, "current", "bin", "app")); err != nil {
			t.Fatalf("%s has no artifact: %v", s.Name, err)
		}
	}

	r2 := newRig(t)
	c, d := r2.service("c", nil), r2.service("d", nil)
	r2.commit("ok")
	r2.dep.Deploy(context.Background(), []*services.Service{c, d}, "", true)
	if n := r2.builds(); n != 2 {
		t.Fatalf("services without share_build built %d times, want 2", n)
	}
}

func TestKeeperBuildsAtTheTargetCommit(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", nil)
	first := r.commit("ok")
	r.commit("ok", "later")
	r.dep.Deploy(context.Background(), []*services.Service{s}, first, true)
	if CurrentSHA(s) != first {
		t.Fatalf("current %s, want %s", CurrentSHA(s), first)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "releases", first, "bin", "mode")); err != nil {
		t.Fatal(err)
	}
}
