package deploy

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// Restart restarts s on the version that is current, through the same path a
// deploy takes after the build: drain (lifecycle) or busy_check, stop, start,
// settle on health, resume (D-161). It builds nothing, so it works when the
// network or the remote does not. A restart that does not settle goes back to
// the previous good version when there is one. It is always the owner's own
// command: no cooldown and no hourly cap, like a manual deploy.
func (d *Deployer) Restart(ctx context.Context, s *services.Service) Result {
	return d.restart(ctx, s, false)
}

// RestartKeep is Restart for a changed declaration (D-377): when the service
// does not settle it is stopped and reported, not switched to the previous
// release, because the release is not what went wrong.
func (d *Deployer) RestartKeep(ctx context.Context, s *services.Service) Result {
	return d.restart(ctx, s, true)
}

func (d *Deployer) restart(ctx context.Context, s *services.Service, keep bool) (out Result) {
	if d.refuseInstall(s, "restart") {
		return Result{Service: s.Name, Result: ResultSkipped, Detail: "安装型服务，没有进程"}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	defer supervise.Long(d.Home, d.Clock, s.LongestDeploy(true))()
	if s.External() || s.Way == "docker" {
		return d.restartExternal(ctx, s)
	}
	start := d.Clock.Now()
	cur := CurrentSHA(s)
	res := Result{Service: s.Name, From: cur, To: cur, Result: ResultFailed}
	if d.parked[s.Name] != nil { // a switch already waits for this service's drain (D-292)
		d.notify("服务 %s 的重启没有开始：上一次部署或重启仍在等服务空闲或排空", s.Name)
		res.Result, res.Detail = ResultSkipped, "上一次部署或重启仍在等服务空闲或排空"
		return res
	}
	parked := false // Advance records, notifies and clears it when the restart is done
	defer func() {
		if !parked {
			out.Manual = true
			record(s, out, start, d.Clock.Now())
		}
	}()
	fail := func(format string, a ...any) Result {
		d.notify("服务 "+s.Name+" 重启失败（未重启）："+format, a...)
		return res
	}
	if Spec(s).OwnerStopped() { // D-212
		res.Detail = "服务由 owner 停止"
		return fail("服务由 owner 停止；foreman start %s 启动", s.Name)
	}
	if cur == "" {
		res.Detail = "没有已部署的版本"
		return fail("没有已部署的版本；先执行 foreman deploy %s", s.Name)
	}
	d.busyWhat = "重启 " + short(cur)
	defer func() {
		if !parked {
			delete(d.busyWaits, s.Name)
			clearManualWait(s)
		}
	}()
	drained := false
	defer func() {
		if drained {
			d.resume(ctx, s)
		}
	}()
	var failed error // why the restart is given up
	var next time.Time
	// idle asks busy_check, at most every BusyEvery, whether the wait is over (D-631).
	idle := func(ctx context.Context) bool {
		if d.Clock.Now().Before(next) {
			return false
		}
		next = d.Clock.Now().Add(BusyEvery)
		busy, why, err := d.busyNow(ctx, s)
		switch {
		case Spec(s).OwnerStopped(): // stopped while it waited
			failed = errors.New("服务由 owner 停止")
		case err != nil:
			failed = fmt.Errorf("%s%w", checkFailed, err)
		case busy:
			d.showWait(s, why, true)
			return false
		}
		return true
	}
	finish := func(ctx context.Context) Result {
		if failed != nil {
			res.Detail = failed.Error()
			return fail("%v", failed)
		}
		return d.restartNow(ctx, s, res, cur, keep)
	}
	var job *drainJob
	if s.Lifecycle != "" {
		job, failed = d.finalWait(ctx, s, &drained, true)
	} else if !idle(ctx) {
		job = &drainJob{s: s, manual: true, what: d.busyWhat, start: start, ready: idle}
	}
	if job != nil { // not ready: the restart goes on in a later poll (D-292, D-631)
		drained, parked, job.restart, job.report = false, true, true, keep
		job.finish = finish
		return d.park(job)
	}
	return finish(ctx)
}

// checkFailed begins the detail of a restart given up on a failing busy_check.
const checkFailed = "检查本身失败："

// restartNow stops s, starts it on cur and settles; res is the outcome so far.
func (d *Deployer) restartNow(ctx context.Context, s *services.Service, res Result, cur string, keep bool) Result {
	grace := d.stopGrace(s)
	if !d.Sup.Stop(s.Name, grace) {
		res.Detail = unknownProc
		d.notify("服务 %s 重启失败（未重启）：%s", s.Name, res.Detail)
		return res
	}
	why := d.startAndSettle(ctx, s)
	if why == "" {
		res.Result = ResultOK
		d.notify("服务 %s 已重启（版本 %s）", s.Name, short(cur))
		return res
	}
	res.Detail = why
	d.Sup.Stop(s.Name, grace)
	if keep {
		d.notify("服务 %s 重启后健康检查未通过（%s），服务已停止", s.Name, why)
		return res
	}
	prev := services.ReadTrim(filepath.Join(s.Dir, "run", "prev_good"))
	if prev == "" || prev == cur {
		d.notify("服务 %s 重启后健康检查未通过（%s），没有可回滚的版本，服务已停止", s.Name, why)
		return res
	}
	if refused := d.refuseRollback(ctx, s, prev); refused != "" {
		res.Detail = why + "；回滚被拒绝：" + refused
		d.notify("服务 %s 重启后健康检查未通过（%s），回滚被拒绝，没有切回 %s：%s；停在当前版本，由 supervisor 按退避重试", s.Name, why, short(prev), refused)
		return res
	}
	if err := link(s.Dir, prev); err != nil {
		d.notify("服务 %s 重启后健康检查未通过（%s），回滚也失败：%v", s.Name, why, err)
		return res
	}
	res.To = prev
	if err := d.Sup.Start(Spec(s), false); err != nil {
		d.notify("服务 %s 重启后健康检查未通过（%s），回滚后启动失败：%v", s.Name, why, err)
		return res
	}
	res.Result = ResultRolledBack
	d.notify("服务 %s 重启后健康检查未通过（%s），已回滚到 %s", s.Name, why, short(prev))
	return res
}
