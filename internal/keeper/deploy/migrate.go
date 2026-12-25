package deploy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// migrateStep runs the service's migration before its switch (D-171). The
// migration runs at most once per commit and repository, whichever service
// reaches it first, and only when a file under migrate_paths changed since the
// service's live version (or that cannot be told). A failure is remembered for
// the commit: the services after it do not switch either, and nothing is
// restarted. A declared migrate_check then has to pass (every migration of the
// commit applied). It returns nil when the switch may go on.
func (d *Deployer) migrateStep(ctx context.Context, s *services.Service, from, sha string) error {
	if len(s.Migrate) == 0 {
		return nil
	}
	key := s.Repo + "@" + sha
	if d.migrated == nil {
		d.migrated = map[string]error{}
	}
	err, done := d.migrated[key]
	if !done {
		files, known := d.changedFiles(ctx, s.Repo, from, sha)
		if known && !s.MigrationChanged(files) {
			err = nil
		} else {
			err = d.runIn(ctx, s, d.workspaceDir(s.Repo), s.Migrate, sha, s.MigrateTimeout, "迁移")
			if err == nil {
				if d.ranMigration == nil {
					d.ranMigration = map[string]bool{}
				}
				d.ranMigration[key] = true
				d.notify("服务 %s 的新版本 %s 已先执行数据库迁移", s.Name, short(sha))
			}
		}
		d.migrated[key] = err
	}
	if err != nil {
		return &migrationError{fmt.Errorf("数据库迁移失败，没有重启任何服务：%w", err)}
	}
	if len(s.MigrateCheck) > 0 {
		if err := d.runIn(ctx, s, filepath.Join(s.Dir, "releases", sha), s.MigrateCheck, sha, time.Minute, "迁移检查"); err != nil {
			return &migrationError{fmt.Errorf("迁移后检查未通过：%w", err)}
		}
	}
	return nil
}

// migrationError marks a failure of migrate or of the check after it: nothing
// was switched and the owner's deploy that hit it is held again (D-227).
type migrationError struct{ error }

func (e *migrationError) Unwrap() error { return e.error }

// forgetFailedMigrations drops the failures, keeps the successes: a failed
// migration is not run again by the services of the same batch, but the next
// batch (the owner fixed the cause and deployed again) runs it afresh.
func (d *Deployer) forgetFailedMigrations() {
	for k, err := range d.migrated {
		if err != nil {
			delete(d.migrated, k)
		}
	}
}

// Refresh fetches the build workspace of repo, if there is one, so that
// `foreman status` compares the live version with what was just merged even
// when no deploy runs (deploy = owner, cooldown, a deferred wait).
func (d *Deployer) Refresh(ctx context.Context, repo string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	dir := d.workspaceDir(repo)
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		_ = d.fetchSource(ctx, repo, dir)
	}
}

// auxEnv is the environment of every auxiliary command the keeper runs for a
// service (migrate, migrate_check, busy_check): one function, so they cannot
// drift (D-616). KEEPER_SHA is left out without a commit (busy_check).
func (d *Deployer) auxEnv(s *services.Service, sha string) []string {
	env := append(os.Environ(), "KEEPER_SERVICE="+s.Name, "KEEPER_SERVICE_DIR="+s.Dir, "KEEPER_WORKSPACE="+d.workspaceDir(s.Repo))
	if sha != "" {
		env = append(env, "KEEPER_SHA="+sha)
	}
	if d.Sup != nil {
		env = append(env, "KEEPER_SECRETS="+d.Sup.SecretsDir)
	}
	for k, v := range s.Env {
		env = append(env, k+"="+v)
	}
	return env
}

// runIn runs argv ({sha} expanded) in dir with auxEnv. The keeper reads no
// secret: a command names the file itself ($KEEPER_SECRETS/...). The error
// carries only the tail of the output.
func (d *Deployer) runIn(ctx context.Context, s *services.Service, dir string, argv []string, sha string, limit time.Duration, what string) error {
	ws := d.workspaceDir(s.Repo)
	argv = expand(argv, sha, ws)
	ctx, cancel := clock.WithTimeout(ctx, d.Clock, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = d.auxEnv(s, sha)
	out, err := cmd.CombinedOutput()
	switch {
	case err == nil:
		return nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("%s超过 %s：%s", what, limit, tail(string(out), 200))
	}
	return fmt.Errorf("%s：%v：%s", what, err, tail(string(out), 200))
}
