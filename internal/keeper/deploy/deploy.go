package deploy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	// Probes replaces the HTTP health probe of a service by name (tests);
	// Check adds a check of the new release before the switch (foreman
	// itself: `foreman version`).
	Probes map[string]func(ctx context.Context) bool
	Check  map[string]func(ctx context.Context, release string) error
	// ConfigCheck: a rollback to a release that rejects the live config is refused (D-307).
	ConfigCheck map[string]func(ctx context.Context, release string) error
	// Gate decides, per commit, whether a service may be deployed (foreman
	// itself: CI green on the commit). Not ok means "not now": the keeper asks
	// again later. Nil allows everything.
	Gate func(ctx context.Context, s *services.Service, sha string) (ok bool, why string)
	// StopGrace defaults to supervise.StopGrace.
	StopGrace time.Duration

	mu       sync.Mutex
	built    map[string]string // repo -> commit the workspace was last built at, for share_build
	migrated map[string]error  // repo@commit -> outcome of its migration (migrate.go)
	cooldown map[string]time.Time
	// busyWaits: service -> its running wait for an idle moment; busyWhat
	// names the action for the owner's notice. Both under mu.
	busyWaits map[string]*busyWait
	busyWhat  string
	parked    map[string]*drainJob // service -> its switch waiting for a drain (drainpark.go)
}

// Result is the outcome for one service.
type Result struct {
	Service, From, To, Result, Detail string
	// Retry: skipped by the Gate; the same deploy should be tried again later.
	// Hold: skipped because migrate_check found a pending migration; the owner
	// decides.
	Retry, Hold bool
	// RetryFor is how long a Retry is kept up; zero means RetryFor of the
	// package (a wait for CI).
	RetryFor time.Duration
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
	d.forgetFailedMigrations() // a failure is shared within one batch only: the owner may have fixed the cause
	var out []Result
	for _, s := range svcs {
		start := d.Clock.Now()
		d.busyWhat = "部署 " + short(sha)
		r := d.one(ctx, s, sha, manual)
		parked := r.Result == ResultDraining // Advance records and clears it when the switch is done
		if !r.Retry && !parked {
			delete(d.busyWaits, s.Name) // the wait ended with this deploy; a deferred one keeps counting
		}
		out = append(out, r)
		if r.Result != ResultSkipped && !parked {
			record(s, r, start, d.Clock.Now())
		}
		if !r.Retry && !parked {
			clearPending(s) // the wait is over now, not when the whole batch is: status must not show a live deploy as waiting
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
	if d.parked[s.Name] != nil { // a switch is already waiting for this service's drain (D-292)
		res.Result, res.Detail = ResultSkipped, "上一次部署或重启仍在等服务排空"
		return res
	}
	// The owner's own command waits for an idle service; an automatic deploy defers instead.
	if err := d.idleIfManual(ctx, s, manual); err != nil {
		return fail("%v", err)
	}
	var err error
	if sha, err = d.checkout(ctx, s, sha); err != nil {
		return fail("%v", err)
	}
	res.To = sha
	if r, stop, err := d.preChecks(ctx, s, res, sha, manual); err != nil {
		return fail("%v", err)
	} else if stop {
		return r
	}
	if err := d.build1(ctx, s, sha); err != nil {
		return fail("%v", err)
	}
	if sha == res.From && !manual {
		res.Result, res.Detail = ResultSkipped, "已是当前版本"
		return res
	}
	if err := d.idleIfManual(ctx, s, manual); err != nil {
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
	if r, stop, err := d.beforeDrain(ctx, s, res, sha, manual); err != nil {
		return fail("%v", err)
	} else if stop {
		return r
	}
	// A busy service must not be switched under: ask again, right before
	// switching. A service with a lifecycle is drained and resumed after the
	// deploy, whatever its outcome (lifecycle.go, D-140).
	drained := false
	defer func() {
		if drained {
			d.resume(ctx, s)
		}
	}()
	job, err := d.finalWait(ctx, s, &drained, manual)
	if err != nil {
		return fail("%v", err)
	}
	if job != nil { // the service is draining but not ready: the switch goes on in a later poll (D-292)
		drained = false // finish resumes it
		at := res       // the named result is overwritten by the return below
		job.finish = func(ctx context.Context) Result {
			defer d.resume(ctx, s)
			return d.afterDrain(ctx, s, at, sha, manual)
		}
		pr := d.park(job)
		pr.From, pr.To = res.From, sha
		return pr
	}
	return d.afterDrain(ctx, s, res, sha, manual)
}

// idleIfManual makes the owner's own deploy wait for an idle service.
func (d *Deployer) idleIfManual(ctx context.Context, s *services.Service, manual bool) error {
	if !manual {
		return nil
	}
	return d.idleBefore(ctx, s)
}

// beforeDrain is what an automatic deploy still checks once the release is
// installed: a pending migration the owner has to run (migrate_check without
// migrate holds the deploy and asks) and a service that became busy meanwhile.
func (d *Deployer) beforeDrain(ctx context.Context, s *services.Service, res Result, sha string, manual bool) (r Result, stop bool, err error) {
	// migrate_check gates the owner's own deploy too (D-227): an answer or a command
	// is not proof that the migration ran.
	if len(s.MigrateCheck) > 0 && len(s.Migrate) == 0 {
		if err := d.migrateCheck(ctx, s, sha); err != nil {
			res.Result, res.Detail, res.Hold = ResultSkipped, err.Error(), true
			return res, true, nil
		}
	}
	if manual {
		return res, false, nil
	}
	r, stop, err = d.busyDefer(ctx, s, res)
	return r, stop, err
}

// beforeSwitch runs the migration (a failure also cools the service down) and
// refuses a switch beside a foreign instance of the service.
func (d *Deployer) beforeSwitch(ctx context.Context, s *services.Service, from, sha string) error {
	// Refuse before the migration: a database must not change for a switch that will not happen.
	if why := d.foreignProcess(ctx, s); why != "" {
		return errors.New(why)
	}
	if err := d.migrateStep(ctx, s, from, sha); err != nil {
		d.cooldown[s.Name] = d.Clock.Now().Add(Cooldown)
		return err
	}
	return nil
}

// preChecks are the reasons an automatic deploy does not go on once the
// commit is checked out: nothing that deploys the service changed, the deploy
// window is closed, the service is busy, or CI of the commit is not green.
// stop means r is the answer; the owner's manual deploy skips all of them.
func (d *Deployer) preChecks(ctx context.Context, s *services.Service, res Result, sha string, manual bool) (r Result, stop bool, err error) {
	if manual {
		return res, false, nil
	}
	if sha == res.From {
		res.Result, res.Detail = ResultSkipped, "已是当前版本"
		return res, true, nil
	}
	if why := d.notAffected(ctx, s, res.From, sha); why != "" {
		res.Result, res.Detail = ResultSkipped, why
		return res, true, nil
	}
	if r, ok := d.outsideWindow(s, res); ok {
		return r, true, nil
	}
	if r, ok, err := d.busyDefer(ctx, s, res); err != nil || ok {
		return r, ok, err
	}
	if d.Gate != nil {
		if ok, why := d.Gate(ctx, s, sha); !ok {
			res.Result, res.Detail, res.Retry = ResultSkipped, why, true
			return res, true, nil
		}
	}
	return res, false, nil
}

// build1 builds the checked-out commit, once per commit for services with
// share_build.
func (d *Deployer) build1(ctx context.Context, s *services.Service, sha string) error {
	// The key holds the build argv: two services of one repository that build
	// differently (pyside's uv sync, the Go binary) must not take each other's output.
	key := s.Repo + "\x00" + strings.Join(s.Build, "\x00")
	if s.ShareBuild && d.built[key] == sha {
		return nil
	}
	delete(d.built, key)
	if err := d.build(ctx, s); err != nil {
		return err
	}
	d.built[key] = sha
	return nil
}

// busyWait is one service's wait for an idle moment: when it began and
// whether busy_max has passed (then the deploy goes on, D-213).
type busyWait struct {
	since time.Time
	over  bool
}

// busyNow reports whether s is busy and, if so, why the deploy still waits.
// A busy_check that fails counts as busy (its error is part of why). After
// busy_max the answer is false, with one notice to the owner. A service the
// owner stopped runs nothing, so it never waits (D-212).
func (d *Deployer) busyNow(ctx context.Context, s *services.Service) (bool, string) {
	if len(s.BusyCheck) == 0 || spec(s).OwnerStopped() {
		return false, ""
	}
	if d.busyWaits == nil {
		d.busyWaits = map[string]*busyWait{}
	}
	busy, err := d.busy(ctx, s)
	if err == nil && !busy {
		delete(d.busyWaits, s.Name)
		return false, ""
	}
	w := d.busyWaits[s.Name]
	if w == nil {
		w = &busyWait{since: d.Clock.Now()}
		d.busyWaits[s.Name] = w
	}
	if w.over {
		return false, ""
	}
	waited := d.Clock.Now().Sub(w.since)
	if waited >= s.BusyMax {
		w.over = true
		d.notify("服务 %s 忙了 %s，按上限照常%s", s.Name, humanDur(s.BusyMax), d.busyWhat)
		return false, ""
	}
	why := fmt.Sprintf("等空闲（已等 %s，上限 %s）", humanDur(waited), humanDur(s.BusyMax))
	if err != nil {
		why += "；" + err.Error()
	}
	return true, why
}

func humanDur(v time.Duration) string {
	if v >= time.Hour && v%time.Hour == 0 {
		return fmt.Sprintf("%d 小时", v/time.Hour)
	}
	return fmt.Sprintf("%d 分钟", int(v.Minutes()))
}

// waitIdle waits while busy_check reports busy (or fails), at most busy_max.
func (d *Deployer) waitIdle(ctx context.Context, s *services.Service) error {
	for {
		busy, why := d.busyNow(ctx, s)
		if !busy {
			return nil
		}
		d.showWait(s, why, true)
		if err := d.wait(ctx, BusyEvery); err != nil {
			return err
		}
	}
}

func (d *Deployer) busy(ctx context.Context, s *services.Service) (bool, error) {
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
	case errors.As(err, &ee) && slices.Contains(s.BusyCodes(), ee.ExitCode()):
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
	grace := d.stopGrace(s)
	d.Sup.Stop(s.Name, grace)
	if err := link(s.Dir, sha); err != nil {
		res.Detail = err.Error()
		d.notify("服务 %s 切换失败：%v", s.Name, err)
		return res
	}
	if spec(s).OwnerStopped() { // D-212: the owner's stop outlives a deploy; foreman start runs the new current
		res.Result, res.Detail = ResultOK, "服务保持停止"
		d.notify("服务 %s 已部署 %s，服务保持停止；foreman start %s 启动", s.Name, short(sha), s.Name)
		return res
	}
	why := d.startAndSettle(ctx, s)
	if why == "" {
		d.markGood(s, prev, sha)
		d.prune(s)
		res.Result = ResultOK
		d.notify("服务 %s 已上线 %s", s.Name, short(sha))
		return res
	}
	d.cooldown[s.Name] = d.Clock.Now().Add(Cooldown)
	res.Detail = why
	d.Sup.Stop(s.Name, grace)
	if prev == "" {
		d.notify("服务 %s 部署 %s 失败，没有可回滚的版本，服务已停止：%s", s.Name, short(sha), why)
		return res
	}
	if refused := d.refuseRollback(ctx, s, prev); refused != "" {
		d.notify("服务 %s 部署 %s 失败（%s），回滚被拒绝，没有切回 %s：%s；停在失败版本，由 supervisor 按退避重试", s.Name, short(sha), why, short(prev), refused)
		res.Detail = why + "；回滚被拒绝：" + refused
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
// "no migration pending" (non-zero exit, or not runnable) holds the deploy. It
// runs like the check after a migrate: {sha} is expanded and the command gets
// KEEPER_SHA and the service's env, so it can name the commit it checks.
func (d *Deployer) migrateCheck(ctx context.Context, s *services.Service, sha string) error {
	err := d.runIn(ctx, s, filepath.Join(s.Dir, "releases", sha), s.MigrateCheck, sha, time.Minute, "检查命令")
	if err != nil {
		return fmt.Errorf("migrate_check 未通过（可能有待执行的数据库迁移）：%w", err)
	}
	return nil
}
