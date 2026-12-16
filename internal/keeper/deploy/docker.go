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
// moves current. Recreate brings current up (env edit D-474, start D-478).
type DockerWay interface {
	Ship(ctx context.Context, s *services.Service, workspace, sha, prev string, takeover bool) (rolledBack bool, err error)
	Recreate(ctx context.Context, s *services.Service) error
	Stop(ctx context.Context, s *services.Service) error    // docker compose stop (D-478)
	Restart(ctx context.Context, s *services.Service) error // Stop, then Recreate
}

// oneDocker is the docker way of Deployer.one, after the generic gates
// (deploy=owner, deploy_paths, holds, CI gate, cooldown) have passed. The
// compose project is the process: no drain, no supervision, no migration.
func (d *Deployer) oneDocker(ctx context.Context, s *services.Service, res Result, sha string, manual bool) Result {
	if sha == res.From && !manual {
		res.Result, res.Detail = ResultSkipped, "已是当前版本"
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

// refuseInstall answers stop, start and restart of an install service (D-458): nothing runs.
func (d *Deployer) refuseInstall(s *services.Service, what string) bool {
	if s.IsInstall() {
		d.notify("服务 %s 是安装型服务，没有进程；keeper 不支持 %s，foreman deploy %s 重新安装", s.Name, what, s.Name)
	}
	return s.IsInstall()
}
