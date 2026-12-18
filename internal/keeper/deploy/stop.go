package deploy

import (
	"context"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// StopService is `foreman stop <service>` (D-208): the owner's stop marker
// first, so reconcile never brings the service back, then the process group
// (SIGTERM, SIGKILL after stop_grace), or docker compose stop of a docker
// service (D-478). foremand is refused: the keeper's job is to keep it alive (D-140).
func (d *Deployer) StopService(ctx context.Context, s *services.Service) {
	if s.Name == SelfName {
		d.notify("不能停止 %s：keeper 的职责就是让它一直运行；要重启请用 foreman restart", SelfName)
		return
	}
	if d.refuseInstall(s, "stop") {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := Spec(s).SetStopped(true); err != nil {
		d.notify("服务 %s 停止失败（未写入停止标记）：%v", s.Name, err)
		return
	}
	if s.Way == "docker" {
		if err := d.Docker.Stop(ctx, s); err != nil {
			d.notify("服务 %s 已写入停止标记，但容器没有停止：%v；自动部署不会拉起它", s.Name, err)
			return
		}
	} else if !d.Sup.Stop(s.Name, d.stopGrace(s)) {
		d.notify("服务 %s 已写入停止标记，但进程状态未知，没有停止它；自动部署与保活不会拉起它", s.Name)
		return
	}
	d.notify("服务 %s 已停止（owner）；自动部署与保活都不会拉起它，foreman start %s 恢复", s.Name, s.Name)
}

// StartService is `foreman start <service>`: removes the owner's stop marker
// and starts the service now when nothing runs it.
func (d *Deployer) StartService(ctx context.Context, s *services.Service) {
	if d.refuseInstall(s, "start") {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	sp := Spec(s)
	if err := sp.SetStopped(false); err != nil {
		d.notify("服务 %s 启动失败（无法移除停止标记）：%v", s.Name, err)
		return
	}
	if _, up := d.Sup.Running(s.Name); up {
		d.notify("服务 %s 已在运行", s.Name)
		return
	}
	if !s.External() && CurrentSHA(s) == "" {
		d.notify("服务 %s 已解除停止，但还没有已部署的版本；先执行 foreman deploy %s", s.Name, s.Name)
		return
	}
	var err error
	if s.Way == "docker" { // D-478: docker compose up of the current release
		err = d.Docker.Recreate(ctx, s)
	} else {
		err = d.Sup.Start(sp, false)
	}
	if err != nil {
		d.notify("服务 %s 启动失败：%v", s.Name, err)
		return
	}
	d.notify("服务 %s 已启动", s.Name)
}
