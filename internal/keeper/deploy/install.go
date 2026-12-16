package deploy

import (
	"context"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// oneInstall ships a way = "install" service (D-458): build the commit in the
// usual workspace when a build is declared, keep the artifacts as a release,
// copy them into install_dir and record the commit like a host deploy. There is
// no process, so no drain, switch or settle; a failure before the copy leaves
// the files in install_dir untouched and reports like a host deploy that did
// not switch.
func (d *Deployer) oneInstall(ctx context.Context, s *services.Service, res Result, sha string, manual bool, fail func(string, ...any) Result) Result {
	if sha == res.From && !manual {
		res.Result, res.Detail = ResultSkipped, "已是当前版本"
		return res
	}
	if len(s.Build) > 0 {
		if err := d.build1(ctx, s, sha); err != nil {
			return fail("%v", err)
		}
	}
	if err := d.install(s, sha); err != nil {
		return fail("%v", err)
	}
	if err := s.InstallVerified(ctx, d.Clock, filepath.Join(s.Dir, "releases"), sha, res.From); err != nil {
		return fail("%v", err)
	}
	if err := link(s.Dir, sha); err != nil {
		res.Detail = err.Error()
		d.notify("服务 %s 已安装 %s，但更新 current 失败：%v", s.Name, short(sha), err)
		return res
	}
	d.markGood(s, res.From, sha)
	d.prune(s)
	res.Result = ResultOK
	d.notify("%s", d.liveText(ctx, s, sha))
	return res
}
