package deploy

import (
	"context"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// ExternalDeployMsg is why `foreman deploy` refuses a no-repo service (D-357).
const ExternalDeployMsg = "external services are not deployed; upgrade the program with its own package manager"

// restartExternal restarts a no-repo service (D-357), or a docker one: no
// version, drain or rollback, just stop, start and settle. The caller holds mu.
func (d *Deployer) restartExternal(ctx context.Context, s *services.Service) Result {
	res := Result{Service: s.Name, Result: ResultFailed}
	if Spec(s).OwnerStopped() {
		res.Detail = "服务由 owner 停止"
		d.notify("服务 %s 重启失败（未重启）：服务由 owner 停止；foreman start %s 启动", s.Name, s.Name)
		return res
	}
	if s.Way == "docker" { // D-478
		if err := d.Docker.Restart(ctx, s); err != nil {
			res.Detail = err.Error()
			d.notify("服务 %s 重启失败：%v", s.Name, err)
			return res
		}
		res.Result = ResultOK
		d.notify("服务 %s 已重启", s.Name)
		return res
	}
	grace := d.stopGrace(s)
	if !d.Sup.Stop(s.Name, grace) {
		res.Detail = unknownProc
		d.notify("服务 %s 重启失败（未重启）：%s", s.Name, res.Detail)
		return res
	}
	if why := d.startAndSettle(ctx, s); why != "" {
		res.Detail = why
		d.Sup.Stop(s.Name, grace)
		d.notify("服务 %s 重启后健康检查未通过（%s），服务已停止，由 supervisor 按退避重试", s.Name, why)
		return res
	}
	res.Result = ResultOK
	d.notify("服务 %s 已重启", s.Name)
	return res
}
