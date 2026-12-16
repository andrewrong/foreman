package deploy

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// DockerWay ships a way = "docker" service (D-345; internal/keeper/dockerway).
// Ship exports sha from workspace, builds, brings it up, settles, and on a
// failure rolls back once to prev (rolledBack: prev runs again); the deployer
// moves current. Recreate brings the current release up for an env edit (D-474).
type DockerWay interface {
	Ship(ctx context.Context, s *services.Service, workspace, sha, prev string, takeover bool) (rolledBack bool, err error)
	Recreate(ctx context.Context, s *services.Service) error
}

// oneDocker is the docker way of Deployer.one, after the generic gates
// (deploy=owner, deploy_paths, holds, CI gate, cooldown) have passed. The
// compose project is the process: no drain, no supervision, no migration.
func (d *Deployer) oneDocker(ctx context.Context, s *services.Service, res Result, sha string, manual bool) Result {
	if sha == res.From && !manual {
		res.Result, res.Detail = ResultSkipped, "已是当前版本"
		return res
	}
	if d.Docker == nil {
		res.Detail = "docker 部署方式没有接入"
		d.notify("服务 %s 部署失败（未切换）：%s", s.Name, res.Detail)
		return res
	}
	rolledBack, err := d.Docker.Ship(ctx, s, d.workspaceDir(s.Repo), sha, res.From, d.takeover)
	if err != nil {
		d.cooldown[s.Name] = d.Clock.Now().Add(Cooldown)
		res.Detail = err.Error()
		if rolledBack {
			res.Result = ResultRolledBack
			d.notify("服务 %s 部署 %s 失败（%v），已回滚到 %s", s.Name, short(sha), err, short(res.From))
		} else {
			d.notify("服务 %s 部署 %s 失败（%v）", s.Name, short(sha), err)
		}
		return res
	}
	_ = os.WriteFile(filepath.Join(s.Dir, "releases", sha, stampFile), []byte(fmt.Sprint(d.Clock.Now().UnixNano())), 0o600)
	if err := link(s.Dir, sha); err != nil {
		res.Detail = err.Error()
		d.notify("服务 %s 已启动 %s，但更新 current 失败：%v", s.Name, short(sha), err)
		return res
	}
	d.markGood(s, res.From, sha)
	d.prune(s)
	res.Result = ResultOK
	d.notify("%s", d.liveText(ctx, s, sha)) // D-416: a docker deploy reports live like a host one
	return res
}

// refuseDocker answers stop, start and restart of a docker or install service: its
// containers belong to docker compose, not to the keeper (D-345).
func (d *Deployer) refuseDocker(s *services.Service, what string) bool {
	if s.IsInstall() { // D-458: nothing runs, so there is nothing to stop, start or restart
		d.notify("服务 %s 是安装型服务，没有进程；keeper 不支持 %s，foreman deploy %s 重新安装", s.Name, what, s.Name)
		return true
	}
	if s.Way != "docker" {
		return false
	}
	d.notify("服务 %s 由 docker compose 管理，keeper 不支持 %s；用 docker compose 操作，或 foreman deploy %s 重新部署", s.Name, what, s.Name)
	return true
}
