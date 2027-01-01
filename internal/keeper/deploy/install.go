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
func (d *Deployer) oneInstall(ctx context.Context, s *services.Service, res Result, sha string, fail func(string, ...any) Result) Result {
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
	return d.landed(ctx, s, res, sha, "已安装")
}
