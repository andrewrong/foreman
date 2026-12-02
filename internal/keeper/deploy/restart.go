package deploy

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// Restart restarts s on the version that is current, through the same path a
// deploy takes after the build: drain (lifecycle) or busy_check, stop, start,
// settle on health, resume (D-161). It builds nothing, so it works when the
// network or the remote does not. A restart that does not settle goes back to
// the previous good version when there is one. It is always the owner's own
// command: no cooldown and no hourly cap, like a manual deploy.
func (d *Deployer) Restart(ctx context.Context, s *services.Service) Result {
	d.mu.Lock()
	defer d.mu.Unlock()
	start := d.Clock.Now()
	cur := CurrentSHA(s)
	res := Result{Service: s.Name, From: cur, To: cur, Result: ResultFailed}
	defer func() { record(s, res, start, d.Clock.Now()) }()
	fail := func(format string, a ...any) Result {
		d.notify("服务 "+s.Name+" 重启失败（未重启）："+format, a...)
		return res
	}
	if spec(s).OwnerStopped() { // D-212
		res.Detail = "服务由 owner 停止"
		return fail("服务由 owner 停止；foreman start %s 启动", s.Name)
	}
	if cur == "" {
		res.Detail = "没有已部署的版本"
		return fail("没有已部署的版本；先执行 foreman deploy %s", s.Name)
	}
	d.busyWhat = "重启 " + short(cur)
	defer delete(d.busyWaits, s.Name)
	defer clearManualWait(s)
	drained := false
	defer func() {
		if drained {
			d.resume(ctx, s)
		}
	}()
	if err := d.finalWait(ctx, s, &drained, true); errors.Is(err, errDrainTimeout) {
		res.Detail = "排空超时"
		return fail("等了 %g 小时服务仍未排空，放弃本次重启并让服务恢复正常工作；可再执行 foreman restart %s", DrainMax.Hours(), s.Name)
	} else if err != nil {
		res.Detail = err.Error()
		return fail("%v", err)
	}
	grace := d.stopGrace(s)
	d.Sup.Stop(s.Name, grace)
	why := d.startAndSettle(ctx, s)
	if why == "" {
		res.Result = ResultOK
		d.notify("服务 %s 已重启（版本 %s）", s.Name, short(cur))
		return res
	}
	res.Detail = why
	d.Sup.Stop(s.Name, grace)
	prev := readTrim(filepath.Join(s.Dir, "run", "prev_good"))
	if prev == "" || prev == cur {
		d.notify("服务 %s 重启后健康检查未通过（%s），没有可回滚的版本，服务已停止", s.Name, why)
		return res
	}
	if err := link(s.Dir, prev); err != nil {
		d.notify("服务 %s 重启后健康检查未通过（%s），回滚也失败：%v", s.Name, why, err)
		return res
	}
	res.To = prev
	if err := d.Sup.Start(spec(s), false); err != nil {
		d.notify("服务 %s 重启后健康检查未通过（%s），回滚后启动失败：%v", s.Name, why, err)
		return res
	}
	res.Result = ResultRolledBack
	d.notify("服务 %s 重启后健康检查未通过（%s），已回滚到 %s", s.Name, why, short(prev))
	return res
}
