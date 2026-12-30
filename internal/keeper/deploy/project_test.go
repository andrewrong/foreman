package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
	"github.com/andrewrong/foreman/internal/testkit"
)

// migrationRig is two services of one repository that declare the same
// migration command. The command counts its runs and records which version
// each service ran when it was called.
type migrationRig struct {
	*rig
	a, b         *services.Service
	count, trace string
	failFlag     string
}

func newMigrationRig(t *testing.T) *migrationRig {
	t.Helper()
	m := &migrationRig{rig: newRig(t)}
	dir := t.TempDir()
	m.count, m.trace, m.failFlag = filepath.Join(dir, "runs"), filepath.Join(dir, "trace"), filepath.Join(dir, "fail")
	script := "echo run >> " + m.count + `; (readlink "$KEEPER_SERVICE_DIR/current" || echo none) >> ` + m.trace +
		"; test ! -e " + m.failFlag
	edit := func(s *services.Service) { s.ShareBuild, s.Migrate = true, []string{"sh", "-c", script} }
	m.a, m.b = m.service("a", edit), m.service("b", edit)
	return m
}

func (m *migrationRig) runs() int {
	b, _ := os.ReadFile(m.count)
	return strings.Count(string(b), "run")
}

func (m *migrationRig) deploy(manual bool) []Result {
	return m.dep.Deploy(context.Background(), []*services.Service{m.a, m.b}, "", manual)
}

// test:keeper-migrates-once-before-switch (D-171): the migration runs once per
// commit for all services of the repository, only when migrations changed since
// the live version, and before any of them is switched.
func TestKeeperMigratesOnceBeforeSwitch(t *testing.T) {
	t.Parallel()
	m := newMigrationRig(t)
	m.commit("ok")
	for _, res := range m.deploy(true) { // nothing live yet: the migration cannot be ruled out
		if res.Result != ResultOK {
			t.Fatalf("first deploy: %+v", res)
		}
	}
	if m.runs() != 1 {
		t.Fatalf("migration ran %d times for two services, want once", m.runs())
	}
	second := m.commit("ok", "docs/note.txt")
	for _, res := range m.deploy(false) {
		if res.Result != ResultOK || res.To != second {
			t.Fatalf("second deploy: %+v", res)
		}
	}
	if m.runs() != 1 {
		t.Fatalf("migration ran for a change that touches no migration (%d runs)", m.runs())
	}
	m.clk.Advance(MinInterval) // the minimum interval between automatic deploys (D-625)
	third := m.commit("ok", "migrations/0002.sql")
	for _, res := range m.deploy(false) {
		if res.Result != ResultOK || res.To != third {
			t.Fatalf("third deploy: %+v", res)
		}
	}
	if m.runs() != 2 {
		t.Fatalf("migration ran %d times, want 2", m.runs())
	}
	b, _ := os.ReadFile(m.trace)
	lines := strings.Fields(string(b))
	if got := lines[len(lines)-1]; got != "releases/"+second {
		t.Fatalf("the migration ran with the service at %q, want the old version releases/%s (before the switch)", got, second)
	}
	if !strings.Contains(m.notices(), "已先执行数据库迁移") || !strings.Contains(m.notices(), "已上线") {
		t.Fatalf("owner not told: %q", m.notices())
	}
}

// test:keeper-migration-failure-stops-restarts (D-171): a failed migration
// restarts nothing, tells the owner, and is not run again for each service.
func TestKeeperMigrationFailureStopsRestarts(t *testing.T) {
	t.Parallel()
	m := newMigrationRig(t)
	first := m.commit("ok")
	m.deploy(true)
	pidA, _ := m.sup.Running("a")
	pidB, _ := m.sup.Running("b")
	testkit.WriteFile(t, m.failFlag, "")
	before := m.runs()
	m.commit("ok", "migrations/0002.sql")
	for _, res := range m.deploy(false) {
		if res.Result != ResultFailed || !strings.Contains(res.Detail, "没有重启任何服务") {
			t.Fatalf("a failed migration must fail the deploy: %+v", res)
		}
	}
	if m.runs() != before+1 {
		t.Fatalf("the failed migration ran %d times", m.runs()-before)
	}
	for _, s := range []*services.Service{m.a, m.b} {
		if CurrentSHA(s) != first {
			t.Fatalf("%s switched to %s over a failed migration", s.Name, CurrentSHA(s))
		}
	}
	if pid, _ := m.sup.Running("a"); pid != pidA {
		t.Fatal("service a was restarted")
	}
	if pid, _ := m.sup.Running("b"); pid != pidB {
		t.Fatal("service b was restarted")
	}
	if !strings.Contains(m.notices(), "数据库迁移失败") {
		t.Fatalf("owner not told: %q", m.notices())
	}
}

// A migrate_check declared next to migrate is a check after it, not a question
// to the owner: it has to pass before the switch.
func TestKeeperMigrateCheckVerifiesAfterMigrate(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", func(s *services.Service) {
		s.Migrate = []string{"true"}
		s.MigrateCheck = []string{"sh", "-c", "test \"{sha}\" = \"$KEEPER_SHA\" && exit 1"}
	})
	r.commit("ok")
	res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", true))
	if res.Result != ResultFailed || !strings.Contains(res.Detail, "迁移后检查未通过") || !res.Hold || CurrentSHA(s) != "" {
		t.Fatalf("%+v", res)
	}
}

// A migrate_check that names the commit ({sha}, KEEPER_SHA) gets it on the
// automatic path too, as it does after a migrate: the held-deploy check of
// optdesk runs `ot migrate check --commit {sha}` and failed with "no commit".
func TestKeeperMigrateCheckGetsTheCommit(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", func(s *services.Service) {
		s.MigrateCheck = []string{"sh", "-c", "test -n \"$KEEPER_SHA\" && test \"{sha}\" = \"$KEEPER_SHA\""}
	})
	sha := r.commit("ok")
	res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", false))
	if res.Result != ResultOK || res.Hold || CurrentSHA(s) != sha {
		t.Fatalf("%+v", res)
	}
}

// test:keeper-busy-defers-without-blocking (D-171): a busy service does not
// hold the keeper's loop. The deploy waits on disk (it survives a keeper
// restart), shows in status, goes out when the service is idle and is given up
// after busy_max.
func TestKeeperBusyDefersWithoutBlocking(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	idle := filepath.Join(t.TempDir(), "idle")
	s := r.service("svc", func(s *services.Service) {
		s.BusyCheck, s.BusyMaxS = []string{"sh", "-c", "test -e " + idle + " || exit 75"}, "2h"
	})
	k, owner := newKeeper(r, s)
	ctx := context.Background()
	testkit.WriteFile(t, idle, "")
	first := r.commit("ok")
	if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", true)); res.Result != ResultOK {
		t.Fatalf("first deploy: %+v", res)
	}
	_ = os.Remove(idle)
	next := r.commit("ok", "main.go")
	poll := func() {
		t.Helper()
		if err := k.Poll(ctx); err != nil {
			t.Fatal(err)
		}
	}
	_ = Enqueue(r.home, Request{ID: "m1", Repo: "acme/app", Files: []string{"main.go"}})
	waits := r.waits // the settle of the first deploy waited; a busy service must add none
	poll()
	if CurrentSHA(s) != first || r.waits != waits {
		t.Fatalf("a busy service blocked the keeper or was switched (current %s, %d waits since)", CurrentSHA(s), r.waits-waits)
	}
	if p, ok := readPending(s); !ok || !strings.Contains(p.Why, "忙") {
		t.Fatalf("the wait is not on disk: %+v %v", p, ok)
	}
	if live := LiveState(ctx, clock.Real(), r.home, s); live.Behind != 1 || live.Text() != "已合并未上线（落后 1 个提交）" {
		t.Fatalf("live state while waiting: %+v", live)
	}
	if st := StatusText(r.home, map[string]*services.Service{"svc": s}, ""); !strings.Contains(st, "已合并未上线") || !strings.Contains(st, "部署等待中") {
		t.Fatalf("status: %s", st)
	}
	k2 := &Keeper{Home: r.home, Clock: r.clk, Dep: r.dep, Sup: r.sup}
	k2.loadPending([]*services.Service{s})
	if p := k2.pend["svc"]; p == nil || p.wait != waitBusy || p.limit != 0 {
		t.Fatalf("the wait did not survive a keeper restart: %+v", k2.pend)
	}

	r.clk.Advance(RetryEvery)
	poll()
	if CurrentSHA(s) != first {
		t.Fatal("deployed while still busy")
	}
	testkit.WriteFile(t, idle, "")
	r.clk.Advance(RetryEvery)
	poll()
	if CurrentSHA(s) != next {
		t.Fatalf("not deployed once idle (current %s)", CurrentSHA(s))
	}
	if _, ok := readPending(s); ok {
		t.Fatal("the wait outlived the deploy")
	}
	if st := StatusText(r.home, map[string]*services.Service{"svc": s}, ""); !strings.Contains(st, "已上线") || strings.Contains(st, "部署等待中") {
		t.Fatalf("status after deploy: %s", st)
	}

	_ = os.Remove(idle)
	r.clk.Advance(MinInterval) // the minimum interval between automatic deploys (D-625)
	head := r.commit("ok", "main2.go")
	_ = Enqueue(r.home, Request{ID: "m2", Repo: "acme/app", Files: []string{"main2.go"}})
	poll()
	r.clk.Advance(2 * time.Hour) // busy_max (D-213): the deploy goes on, it is not given up
	poll()
	if _, ok := readPending(s); ok || CurrentSHA(s) != head || !strings.Contains(told(owner), "忙了 2 小时，按上限照常部署") {
		t.Fatalf("a deploy busy for busy_max did not go on (current %s): %q", CurrentSHA(s), told(owner))
	}
}

// busy_exit names the exit codes that mean busy: `ot scheduler can-restart`
// says "not now" with 1, not with 75.
func TestKeeperBusyExitCodes(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", func(s *services.Service) {
		s.BusyCheck, s.BusyExit = []string{"sh", "-c", "exit 1"}, []int{1}
	})
	busy, _, err := r.dep.busyNow(context.Background(), s)
	if err != nil || !busy {
		t.Fatalf("exit 1 with busy_exit [1]: busy %v, err %v", busy, err)
	}
	s.BusyCheck = []string{"sh", "-c", "exit 75"}
	if _, _, err := r.dep.busyNow(context.Background(), s); err == nil {
		t.Fatal("75 is not in busy_exit [1]: that is a failed check, not a busy service")
	}
}

// test:keeper-deploy-window (D-171): an automatic deploy starts only inside
// the service's deploy window; the owner's own deploy ignores it.
func TestKeeperDeployWindow(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", func(s *services.Service) { s.DeployWindow, s.DeployZone = "22:00-06:00", "UTC" })
	ctx := context.Background()
	r.commit("ok")
	if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", true)); res.Result != ResultOK {
		t.Fatalf("manual deploy outside the window: %+v", res)
	}
	next := r.commit("ok", "n1")
	res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false)) // 12:00 UTC
	if res.Result != ResultSkipped || !res.Retry || res.RetryFor != WindowRetryFor || !strings.Contains(res.Detail, "窗口") {
		t.Fatalf("outside the window: %+v", res)
	}
	r.clk.Advance(10*time.Hour + 30*time.Minute) // 22:30 UTC
	if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false)); res.Result != ResultOK || res.To != next {
		t.Fatalf("inside the window: %+v", res)
	}
}

// test:keeper-deploys-by-diff-since-live (D-171): what deploys a service is
// what changed since its live version, not what the last merge touched.
func TestKeeperDeploysByDiffSinceLive(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", func(s *services.Service) { s.DeployPaths = []string{"src/"} })
	ctx := context.Background()
	r.commit("ok")
	if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", true)); res.Result != ResultOK {
		t.Fatalf("first deploy: %+v", res)
	}
	live := CurrentSHA(s)
	r.commit("ok", "docs/a.md")
	res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false))
	if res.Result != ResultSkipped || res.Retry || CurrentSHA(s) != live {
		t.Fatalf("a docs-only change deployed or waits: %+v", res)
	}
	if text := LiveState(ctx, clock.Real(), r.home, s).Text(); text != "已上线" {
		t.Fatalf("docs only: status %q", text)
	}
	r.commit("ok", "src/配置 说明.txt")     // D-701: git quotes such a name without -z
	head := r.commit("ok", "docs/b.md") // the last merge is docs, the one before it is not
	if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false)); res.Result != ResultOK || res.To != head {
		t.Fatalf("an earlier change under deploy_paths was not deployed: %+v", res)
	}
}

// test:keeper-ci-workflows-gate (D-171): a service that names ci_workflows is
// deployed only when those workflows are green on the commit; the keeper asks
// foremand about exactly them.
func TestKeeperCiWorkflowsGate(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", func(s *services.Service) { s.CIWorkflows = []string{"checks", "ci-go"} })
	k, owner := newKeeper(r, s)
	ctx := context.Background()
	head := r.commit("ok")
	owner.set(func() { owner.ci = "pending" })
	_ = Enqueue(r.home, Request{ID: "c1", Repo: "acme/app", Files: []string{"main.go"}})
	if err := k.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if CurrentSHA(s) != "" || r.builds() != 0 {
		t.Fatal("deployed a commit whose CI is pending")
	}
	if p, ok := readPending(s); !ok || !strings.Contains(p.Why, "CI") {
		t.Fatalf("the CI wait is not recorded: %+v", p)
	}
	owner.set(func() { owner.ci = "green" })
	r.clk.Advance(RetryEvery)
	if err := k.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if CurrentSHA(s) != head {
		t.Fatalf("not deployed after CI went green (current %q)", CurrentSHA(s))
	}
	owner.mu.Lock()
	defer owner.mu.Unlock()
	if len(owner.ciAsked) == 0 || owner.ciAsked[0] != "checks,ci-go" {
		t.Fatalf("asked about %v", owner.ciAsked)
	}
}

// test:keeper-exclusive-refuses-foreign-process (D-171): while another
// manager still runs the service (something answers on its health address that
// is not keeper's child) an exclusive service is not switched.
func TestKeeperExclusiveRefusesForeignProcess(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	foreign := newFakeSvc(t)
	s := r.service("svc", func(s *services.Service) {
		s.Exclusive, s.Health = true, "http://"+foreign.addr()+"/health"
	})
	r.commit("ok")
	foreign.set(func(f *fakeSvc) { f.healthCode = 503 }) // unhealthy, but the port is taken
	res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", true))
	if res.Result != ResultFailed || !strings.Contains(res.Detail, "不是 keeper 看护的") || CurrentSHA(s) != "" {
		t.Fatalf("%+v", res)
	}
	if _, up := r.sup.Running("svc"); up {
		t.Fatal("started a second instance beside the foreign one")
	}
	foreign.srv.Close()
	if res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", true)); res.Result != ResultOK {
		t.Fatalf("after the foreign process is gone: %+v", res)
	}
}

// test:keeper-stop-grace-per-service (D-171): the service's stop_grace beats
// the deployer's and the default; a process that handles SIGTERM is stopped by
// it, not killed.
func TestKeeperStopGracePerService(t *testing.T) {
	t.Parallel()
	d := &Deployer{}
	s := &services.Service{}
	if d.stopGrace(s) != supervise.StopGrace {
		t.Fatal("default grace")
	}
	d.StopGrace = 3 * time.Second
	if d.stopGrace(s) != 3*time.Second {
		t.Fatal("the deployer's grace")
	}
	s.StopGrace = time.Minute
	if d.stopGrace(s) != time.Minute {
		t.Fatal("the service's grace")
	}

	r := newRig(t)
	marker := filepath.Join(t.TempDir(), "graceful")
	svc := r.service("svc", func(s *services.Service) {
		s.Run = []string{"sh", "-c", "trap 'echo bye > " + marker + "; exit 0' TERM; sleep 3600 & wait $!"}
		s.StopGraceS = "20s"
	})
	r.commit("ok")
	if res := one(t, r.dep.Deploy(context.Background(), []*services.Service{svc}, "", true)); res.Result != ResultOK {
		t.Fatalf("first deploy: %+v", res)
	}
	r.commit("ok", "n1")
	if res := one(t, r.dep.Deploy(context.Background(), []*services.Service{svc}, "", true)); res.Result != ResultOK {
		t.Fatalf("second deploy: %+v", res)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the old process was killed before it handled SIGTERM: %v", err)
	}
}

// test:keeper-status-shows-live-vs-merged (D-171): `foreman status` says per
// service whether what was merged is live, from the build workspace alone.
func TestKeeperStatusShowsLiveVsMerged(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", func(s *services.Service) {
		s.DeployPaths, s.DeployWindow, s.DeployZone = []string{"src/"}, "22:00-06:00", "UTC"
	})
	ctx := context.Background()
	m := map[string]*services.Service{"svc": s}
	if st := StatusText(r.home, m, ""); !strings.Contains(st, "未部署") || strings.Contains(st, "已上线") {
		t.Fatalf("nothing deployed yet: %s", st)
	}
	r.commit("ok")
	if res := one(t, r.dep.Deploy(ctx, m2list(m), "", true)); res.Result != ResultOK {
		t.Fatalf("first deploy: %+v", res)
	}
	if st := StatusText(r.home, m, ""); !strings.Contains(st, "已上线") {
		t.Fatalf("at the head: %s", st)
	}
	r.commit("ok", "docs/a.md") // merged, but not something that deploys the service
	if res := one(t, r.dep.Deploy(ctx, m2list(m), "", false)); res.Result != ResultSkipped || res.Retry {
		t.Fatalf("a docs-only merge deployed or waits: %+v", res)
	}
	if st := StatusText(r.home, m, ""); !strings.Contains(st, "已上线") {
		t.Fatalf("a docs-only merge is not unlaunched work: %s", st)
	}
	r.commit("ok", "src/x.go")
	r.commit("ok", "src/y.go")
	// outside the window: fetched, not deployed
	if res := one(t, r.dep.Deploy(ctx, m2list(m), "", false)); res.Result != ResultSkipped || !res.Retry {
		t.Fatalf("outside the window: %+v", res)
	}
	if st := StatusText(r.home, m, ""); !strings.Contains(st, "已合并未上线（落后 3 个提交）") {
		t.Fatalf("merged but not live: %s", st)
	}
}

func m2list(m map[string]*services.Service) []*services.Service { return sorted(m) }

// test:keeper-share-build-needs-same-build (D-171): share_build shares a build
// only between services that build the same way.
func TestKeeperShareBuildNeedsSameBuild(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.service("a", func(s *services.Service) { s.ShareBuild = true })
	b := r.service("b", func(s *services.Service) {
		s.ShareBuild = true
		s.Build = append(append([]string{}, s.Build...), "other")
	})
	c := r.service("c", func(s *services.Service) { s.ShareBuild = true })
	r.commit("ok")
	r.dep.Deploy(context.Background(), []*services.Service{a, b, c}, "", true)
	if got := r.builds(); got != 2 {
		t.Fatalf("builds = %d, want 2 (a and c share, b builds on its own)", got)
	}
}

// A failed migration is shared within a batch only: after the owner fixed the
// cause, deploying the same commit again runs the migration again.
func TestKeeperMigrationRetriedInNextBatch(t *testing.T) {
	t.Parallel()
	m := newMigrationRig(t)
	m.commit("ok")
	m.deploy(true)
	m.commit("ok", "migrations/0002.sql")
	testkit.WriteFile(t, m.failFlag, "")
	m.deploy(false)
	_ = os.Remove(m.failFlag)
	for _, res := range m.deploy(true) {
		if res.Result != ResultOK {
			t.Fatalf("after the fix: %+v", res)
		}
	}
}

// The exclusive refusal comes before the migration: the database must not
// change for a switch that will not happen.
func TestKeeperExclusiveRefusesBeforeMigrating(t *testing.T) {
	t.Parallel()
	m := newMigrationRig(t)
	foreign := newFakeSvc(t)
	m.a.Exclusive, m.a.Health = true, "http://"+foreign.addr()+"/health"
	m.commit("ok")
	if res := one(t, m.dep.Deploy(context.Background(), []*services.Service{m.a}, "", true)); res.Result != ResultFailed {
		t.Fatalf("%+v", res)
	}
	if m.runs() != 0 {
		t.Fatal("the migration ran although the switch was refused")
	}
}
