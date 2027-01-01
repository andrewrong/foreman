package deploy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// DockerWay ships a way = "docker" service (D-345; internal/keeper/dockerway).
// Ship exports sha from workspace, builds, asks beforeUp (an error stops it
// there), brings it up, settles, and on a failure rolls back once to prev
// (rolledBack: prev runs again); the deployer moves current. Recreate brings
// current up (env edit D-474, start D-478).
type DockerWay interface {
	Ship(ctx context.Context, s *services.Service, workspace, sha, prev string, takeover bool, beforeUp func(context.Context) error) (rolledBack bool, err error)
	Recreate(ctx context.Context, s *services.Service) error
	Stop(ctx context.Context, s *services.Service) error    // docker compose stop (D-478)
	Restart(ctx context.Context, s *services.Service) error // Stop, then Recreate
}

// oneDocker is the docker way of Deployer.one, after the generic gates
// (deploy=owner, deploy_paths, holds, CI gate, cooldown) have passed. The
// compose project is the process: no drain, no supervision, no migration.
func (d *Deployer) oneDocker(ctx context.Context, s *services.Service, res Result, sha string, manual bool) Result {
	// The build takes minutes: busy is asked again after it; a deferral is no failure (D-724).
	var held *Result
	beforeUp := func(ctx context.Context) error {
		if manual {
			return d.waitIdle(ctx, s)
		}
		if r, busy, _ := d.busyDefer(ctx, s, res); busy {
			held = &r
			return errors.New("busy")
		}
		return nil
	}
	rolledBack, err := d.Docker.Ship(ctx, s, d.workspaceDir(s.Repo), sha, res.From, d.takeover, beforeUp)
	if held != nil {
		return *held
	}
	if err != nil {
		d.cooldown[s.Name] = d.Clock.Now().Add(Cooldown)
		res.Detail = err.Error()
		back := ""
		if rolledBack {
			res.Result, back = ResultRolledBack, "，已回滚到 "+short(res.From)
		}
		d.notify("服务 %s 部署 %s 失败（%v）%s", s.Name, short(sha), err, back)
		return res
	}
	_ = os.WriteFile(filepath.Join(s.Dir, "releases", sha, stampFile), []byte(fmt.Sprint(d.Clock.Now().UnixNano())), 0o600)
	return d.landed(ctx, s, res, sha, "已启动")
}

// landed moves current to sha, which already runs (docker) or is installed, and reports it.
func (d *Deployer) landed(ctx context.Context, s *services.Service, res Result, sha, done string) Result {
	if err := link(s.Dir, sha); err != nil {
		res.Detail = err.Error()
		d.notify("服务 %s %s %s，但更新 current 失败：%v", s.Name, done, short(sha), err)
		return res
	}
	d.markGood(s, res.From, sha)
	d.prune(s)
	res.Result = ResultOK
	d.notify("%s", d.liveText(ctx, s, sha)) // D-416: they report live like a host deploy
	return res
}

// refuseInstall answers stop, start and restart of an install service (D-458): nothing runs.
func (d *Deployer) refuseInstall(s *services.Service, what string) bool {
	if s.IsInstall() {
		d.notify("服务 %s 是安装型服务，没有进程；keeper 不支持 %s，foreman deploy %s 重新安装", s.Name, what, s.Name)
	}
	return s.IsInstall()
}
