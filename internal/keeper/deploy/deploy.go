package deploy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// Limits of keeper.yaml deploy.limits.
const (
	MaxPerHour = 10
	Cooldown   = time.Hour
	// BusyExit is the busy_check exit code that means "busy, wait".
	BusyExit = 75
	// BusyEvery is how often a busy service is asked again.
	BusyEvery = 30 * time.Second
)

// Results written to deploy.jsonl.
const (
	ResultOK         = "ok"
	ResultRolledBack = "rolled_back"
	ResultFailed     = "failed"
	ResultSkipped    = "skipped"
)

// Deployer performs deployments. One deploy runs at a time.
type Deployer struct {
	Home  string
	Clock clock.Clock
	Sup   *supervise.Supervisor
	// Remote maps owner/name to a clone URL; default is the GitHub HTTPS URL.
	Remote func(repo string) string
	Notify func(string) // owner-facing text
	// Wait pauses between polls; default waits on Clock.
	Wait         func(ctx context.Context, d time.Duration) error
	BuildTimeout time.Duration
	// Probes, Busy and Check override, per service name, the HTTP health URL,
	// the busy_check argv and add a check of the new release before the switch
	// (foreman itself: `foreman status`, selfcheck).
	Probes map[string]func(ctx context.Context) bool
	Busy   map[string]func(ctx context.Context) (bool, error)
	Check  map[string]func(ctx context.Context, release string) error
	// Drain marks the services that are not switched under running work: they
	// build while busy, then write <home>/keeper/drain.json so no new work
	// starts, and wait there for busy_check (drain.go, D-139).
	Drain map[string]bool
	// Gate decides, per commit, whether a service may be deployed (foreman
	// itself: CI green on the commit). Not ok means "not now": the keeper asks
	// again later. Nil allows everything.
	Gate func(ctx context.Context, s *services.Service, sha string) (ok bool, why string)
	// StopGrace defaults to supervise.StopGrace.
	StopGrace time.Duration

	mu       sync.Mutex
	built    map[string]string // repo -> commit the workspace was last built at, for share_build
	cooldown map[string]time.Time
}

// Result is the outcome for one service.
type Result struct {
	Service, From, To, Result, Detail string
	// Retry: skipped by the Gate; the same deploy should be tried again later.
	// Hold: skipped because migrate_check found a pending migration; the owner
	// decides.
	Retry, Hold bool
}

func (d *Deployer) notify(format string, a ...any) {
	if d.Notify != nil {
		d.Notify(fmt.Sprintf(format, a...))
	}
}

func (d *Deployer) wait(ctx context.Context, dur time.Duration) error {
	if d.Wait != nil {
		return d.Wait(ctx, dur)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-d.Clock.After(dur):
		return nil
	}
}

func spec(s *services.Service) supervise.Spec {
	sp := supervise.Spec{Name: s.Name, Dir: s.Dir, Run: s.Run, Env: s.Env, Health: s.Health, LogMax: s.LogMax}
	if !s.SettleIgnoreHlth { // its health says nothing about the process (pyside)
		sp.RestartUnhealthy = s.RestartUnhealthy
	}
	return sp
}

// Spec is the supervisor's view of s.
func Spec(s *services.Service) supervise.Spec { return spec(s) }

// CurrentSHA is the version current points at; "" when there is none.
func CurrentSHA(s *services.Service) string {
	t, err := os.Readlink(filepath.Join(s.Dir, "current"))
	if err != nil {
		return ""
	}
	return filepath.Base(t)
}

// Deploy deploys sha (empty: the head of the service's branch) to each of
// names, in the order given. manual is the owner's own command: it ignores the
// stop marker, the cooldown, the "already current" check and the hourly cap.
func (d *Deployer) Deploy(ctx context.Context, svcs []*services.Service, sha string, manual bool) []Result {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.built == nil {
		d.built, d.cooldown = map[string]string{}, map[string]time.Time{}
	}
	var out []Result
	for _, s := range svcs {
		start := d.Clock.Now()
		r := d.one(ctx, s, sha, manual)
		out = append(out, r)
		if r.Result != ResultSkipped {
			record(s, r, start, d.Clock.Now())
		}
	}
	return out
}

func (d *Deployer) skipReason(s *services.Service, manual bool) string {
	if manual {
		return ""
	}
	if spec(s).OwnerStopped() {
		return "服务由 owner 停止，不自动部署"
	}
	if until := d.cooldown[s.Name]; d.Clock.Now().Before(until) {
		return "上次部署失败，冷却到 " + until.Format("15:04")
	}
	if deploysSince(s, d.Clock.Now().Add(-time.Hour)) >= MaxPerHour {
		return fmt.Sprintf("每小时最多 %d 次部署", MaxPerHour)
	}
	return ""
}

func (d *Deployer) one(ctx context.Context, s *services.Service, sha string, manual bool) (res Result) {
	res = Result{Service: s.Name, From: CurrentSHA(s), Result: ResultFailed}
	fail := func(format string, a ...any) Result {
		res.Detail = fmt.Sprintf(format, a...)
		d.notify("服务 %s 部署失败（未切换）：%s", s.Name, res.Detail)
		return res
	}
	if why := d.skipReason(s, manual); why != "" {
		res.Result, res.Detail = ResultSkipped, why
		return res
	}
	if err := d.idleBefore(ctx, s); err != nil {
		return fail("%v", err)
	}
	var err error
	if sha, err = d.checkout(ctx, s, sha); err != nil {
		return fail("%v", err)
	}
	res.To = sha
	if d.Gate != nil && !manual {
		if ok, why := d.Gate(ctx, s, sha); !ok {
			res.Result, res.Detail, res.Retry = ResultSkipped, why, true
			return res
		}
	}
	if err := d.build1(ctx, s, sha); err != nil {
		return fail("%v", err)
	}
	if sha == res.From && !manual {
		res.Result, res.Detail = ResultSkipped, "已是当前版本"
		return res
	}
	if err := d.idleBefore(ctx, s); err != nil {
		return fail("%v", err)
	}
	if err := d.install(s, sha); err != nil {
		return fail("%v", err)
	}
	if chk := d.Check[s.Name]; chk != nil {
		if err := chk(ctx, filepath.Join(s.Dir, "releases", sha)); err != nil {
			return fail("自检未通过：%v", err)
		}
	}
	if len(s.MigrateCheck) > 0 && !manual {
		if err := d.migrateCheck(ctx, s, sha); err != nil {
			res.Result, res.Detail, res.Hold = ResultSkipped, err.Error(), true
			return res
		}
	}
	// A busy self (sessions running) must not be switched under: ask again,
	// right before switching.
	if d.Drain[s.Name] {
		defer ClearDrain(d.Home) // after the switch and settle, or on any failure
	}
	if err := d.finalWait(ctx, s, sha); errors.Is(err, errDrainTimeout) {
		return fail("等了 %g 小时仍有会话在跑，放弃本次部署并恢复派发；下次合并或 foreman deploy %s 会再试", DrainMax.Hours(), s.Name)
	} else if err != nil {
		return fail("%v", err)
	}
	return d.switchTo(ctx, s, res, sha)
}

// build1 builds the checked-out commit, once per commit for services with
// share_build.
func (d *Deployer) build1(ctx context.Context, s *services.Service, sha string) error {
	if s.ShareBuild && d.built[s.Repo] == sha {
		return nil
	}
	delete(d.built, s.Repo)
	if err := d.build(ctx, s); err != nil {
		return err
	}
	d.built[s.Repo] = sha
	return nil
}

// waitIdle runs busy_check until it does not report busy (exit 75).
func (d *Deployer) waitIdle(ctx context.Context, s *services.Service) error {
	for {
		busy, err := d.busy(ctx, s)
		if err != nil {
			return err
		}
		if !busy {
			return nil
		}
		if err := d.wait(ctx, BusyEvery); err != nil {
			return err
		}
	}
}

func (d *Deployer) busy(ctx context.Context, s *services.Service) (bool, error) {
	if f := d.Busy[s.Name]; f != nil {
		return f(ctx)
	}
	if len(s.BusyCheck) == 0 {
		return false, nil
	}
	cmd := exec.CommandContext(ctx, s.BusyCheck[0], s.BusyCheck[1:]...)
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return false, err
	}
	cmd.Dir = s.Dir
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return false, nil
	case errors.As(err, &ee) && ee.ExitCode() == BusyExit:
		return true, nil
	}
	return false, fmt.Errorf("busy_check: %w", err)
}

func (d *Deployer) healthy(ctx context.Context, s *services.Service) bool {
	if p := d.Probes[s.Name]; p != nil {
		return p(ctx)
	}
	return supervise.Healthy(ctx, s.Health)
}

func link(dir, sha string) error {
	tmp := filepath.Join(dir, "current.new")
	_ = os.Remove(tmp)
	if err := os.Symlink(filepath.Join("releases", sha), tmp); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "current"))
}

// switchTo flips current, restarts the service and settles; a failed settle
// rolls back to the version that was current.
func (d *Deployer) switchTo(ctx context.Context, s *services.Service, res Result, sha string) Result {
	prev := res.From
	grace := d.StopGrace
	if grace == 0 {
		grace = supervise.StopGrace
	}
	d.Sup.Stop(s.Name, grace)
	if err := link(s.Dir, sha); err != nil {
		res.Detail = err.Error()
		d.notify("服务 %s 切换失败：%v", s.Name, err)
		return res
	}
	why := d.startAndSettle(ctx, s)
	if why == "" {
		d.markGood(s, prev, sha)
		d.prune(s)
		res.Result = ResultOK
		d.notify("服务 %s 已部署 %s", s.Name, short(sha))
		return res
	}
	d.cooldown[s.Name] = d.Clock.Now().Add(Cooldown)
	res.Detail = why
	d.Sup.Stop(s.Name, grace)
	if prev == "" {
		d.notify("服务 %s 部署 %s 失败，没有可回滚的版本，服务已停止：%s", s.Name, short(sha), why)
		return res
	}
	if err := link(s.Dir, prev); err != nil {
		d.notify("服务 %s 部署 %s 失败，回滚也失败：%v", s.Name, short(sha), err)
		return res
	}
	if err := d.Sup.Start(spec(s), false); err != nil {
		d.notify("服务 %s 部署 %s 失败，回滚后启动失败：%v", s.Name, short(sha), err)
		return res
	}
	res.Result = ResultRolledBack
	d.notify("服务 %s 部署 %s 失败（%s），已回滚到 %s", s.Name, short(sha), why, short(prev))
	return res
}

func short(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// startAndSettle starts the new version and waits for settle_ok consecutive
// healthy polls with the same process; it returns why it failed, "" on
// success. With settle_ignore_health, or no health URL, success is the
// process staying alive for the whole settle_wait.
func (d *Deployer) startAndSettle(ctx context.Context, s *services.Service) string {
	if err := d.Sup.Start(spec(s), true); err != nil {
		return err.Error()
	}
	pid, _ := d.Sup.Running(s.Name)
	polls := max(int(s.SettleWait/s.SettleEvery), s.SettleOK)
	aliveOnly := s.SettleIgnoreHlth || (s.Health == "" && d.Probes[s.Name] == nil)
	ok := 0
	for range polls {
		if err := d.wait(ctx, s.SettleEvery); err != nil {
			return err.Error()
		}
		if now, up := d.Sup.Running(s.Name); !up || now != pid {
			return "进程退出或被替换"
		}
		switch {
		case aliveOnly:
			ok++
		case d.healthy(ctx, s):
			ok++
		default:
			ok = 0
		}
		if !aliveOnly && ok >= s.SettleOK {
			return ""
		}
	}
	if aliveOnly {
		return ""
	}
	return "健康检查未连续通过"
}

// markGood records the version that just settled and the one before it, the
// two prune always keeps with current.
func (d *Deployer) markGood(s *services.Service, prev, sha string) {
	rd := filepath.Join(s.Dir, "run")
	_ = os.MkdirAll(rd, 0o700)
	if prev != "" && prev != sha {
		_ = os.WriteFile(filepath.Join(rd, "prev_good"), []byte(prev), 0o600)
	}
	_ = os.WriteFile(filepath.Join(rd, "good"), []byte(sha), 0o600)
}

func readTrim(p string) string {
	b, _ := os.ReadFile(p)
	return strings.TrimSpace(string(b))
}

// prune keeps the newest s.Keep releases plus current and the previous good
// one, and deletes the rest.
func (d *Deployer) prune(s *services.Service) {
	rel := filepath.Join(s.Dir, "releases")
	ents, err := os.ReadDir(rel)
	if err != nil {
		return
	}
	type v struct {
		sha   string
		stamp int64
	}
	var vs []v
	for _, e := range ents {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		var n int64
		_, _ = fmt.Sscan(readTrim(filepath.Join(rel, e.Name(), stampFile)), &n)
		vs = append(vs, v{e.Name(), n})
	}
	sort.Slice(vs, func(i, j int) bool {
		if vs[i].stamp != vs[j].stamp {
			return vs[i].stamp > vs[j].stamp
		}
		return vs[i].sha > vs[j].sha
	})
	keep := map[string]bool{CurrentSHA(s): true, readTrim(filepath.Join(s.Dir, "run", "prev_good")): true,
		readTrim(filepath.Join(s.Dir, "run", "good")): true}
	for i, x := range vs {
		if i < s.Keep {
			keep[x.sha] = true
		}
	}
	for _, x := range vs {
		if !keep[x.sha] {
			_ = os.RemoveAll(filepath.Join(rel, x.sha))
		}
	}
}

// migrateCheck runs s.MigrateCheck in the new release; any failure to report
// "no migration pending" (non-zero exit, or not runnable) holds the deploy.
func (d *Deployer) migrateCheck(ctx context.Context, s *services.Service, sha string) error {
	cmd := exec.CommandContext(ctx, s.MigrateCheck[0], s.MigrateCheck[1:]...)
	cmd.Dir = filepath.Join(s.Dir, "releases", sha)
	cmd.Env = append(os.Environ(), "KEEPER_SERVICE="+s.Name, "KEEPER_SERVICE_DIR="+s.Dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("migrate_check 未通过（可能有待执行的数据库迁移）：%v：%s", err, tail(string(out), 200))
	}
	return nil
}
