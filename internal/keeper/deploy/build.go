// Package deploy builds, installs, settles and rolls back service versions
// after a merge or on the owner's request (spec/design/keeper.yaml, D-136).
package deploy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/deploy/retry"
	"github.com/andrewrong/foreman/internal/keeper/deploy/toolchain"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// DefaultBuildTimeout is the longest a build may run (keeper.yaml deploy).
const DefaultBuildTimeout = 30 * time.Minute

// git runs git in dir and returns trimmed stdout. Prompts are off: a build
// workspace must never wait for a password.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, tail(errb.String(), 400))
	}
	return strings.TrimSpace(out.String()), nil
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return "..." + s[len(s)-n:]
	}
	return s
}

// workspaceDir is the reusable build checkout of a repository.
func (d *Deployer) workspaceDir(repo string) string {
	return filepath.Join(d.Home, "keeper", "build", filepath.FromSlash(repo))
}

// fetchSource brings the build workspace dir of repo up to date with its
// origin through the Fetch hook (`foreman source fetch`, D-332): the keeper
// runs no network git itself and holds no credential.
func (d *Deployer) fetchSource(ctx context.Context, repo, dir string) error {
	if d.Fetch == nil {
		return errors.New("no source fetcher configured")
	}
	if err := d.Fetch(ctx, repo, dir); err != nil {
		return &retry.FetchError{Err: err}
	}
	return nil
}

// checkout brings the workspace of svc.Repo to sha (empty: the head of the
// service's ref, or of the default branch) and returns the commit it is at.
func (d *Deployer) checkout(ctx context.Context, svc *services.Service, sha string) (string, error) {
	dir := d.workspaceDir(svc.Repo)
	if err := d.fetchSource(ctx, svc.Repo, dir); err != nil {
		return "", err
	}
	rev := sha
	if sha == "" {
		rev = "origin/" + svc.Ref
		if svc.Ref == "" {
			rev = "origin/HEAD"
		}
	}
	sha, err := git(ctx, dir, "rev-parse", "--verify", rev+"^{commit}")
	if err != nil {
		return "", err
	}
	if _, err := git(ctx, dir, "checkout", "-q", "-f", "--detach", sha); err != nil {
		return "", err
	}
	return sha, nil
}

// build runs the declared build argv in the workspace under `mise exec --`: the
// repository's mise.toml is the one source of tool versions, and the build env
// carries no toolchain variable of the keeper's own (D-417). A build that
// breaks that rule is refused before it runs.
func (d *Deployer) build(ctx context.Context, svc *services.Service) error {
	dir := d.workspaceDir(svc.Repo)
	if err := svc.CheckBuild(); err != nil {
		return err
	}
	warn, err := toolchain.Preflight(dir)
	if err != nil {
		return fmt.Errorf("服务 %s 构建被拒绝：%w", svc.Name, err)
	}
	mise := d.Mise
	if mise == "" {
		if mise, err = exec.LookPath("mise"); err != nil {
			return fmt.Errorf("服务 %s 构建被拒绝：keeper 的 PATH 里找不到 mise", svc.Name)
		}
	}
	if warn != "" {
		d.notify("服务 %s 构建提示：%s", svc.Name, warn)
	}
	argv := append([]string{mise, "exec", "--"}, svc.Build...)
	environ := os.Environ
	if d.Environ != nil {
		environ = d.Environ
	}
	if d.PreBuild != nil {
		d.PreBuild(ctx, svc, dir, mise, environ(), d.notify)
	}
	timeout := d.BuildTimeout
	if timeout <= 0 {
		timeout = DefaultBuildTimeout
	}
	ctx, cancel := clock.WithTimeout(ctx, d.Clock, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = toolchain.Env(environ())
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("构建超过 %s：%s", timeout, tail(out.String(), 300))
		}
		return fmt.Errorf("构建失败：%v：%s", err, tail(out.String(), 300))
	}
	return nil
}

// install copies the built artifacts into releases/<sha>/ of the service,
// replacing a half-made or older copy of the same version atomically.
func (d *Deployer) install(svc *services.Service, sha string) error {
	src := d.workspaceDir(svc.Repo)
	rel := filepath.Join(svc.Dir, "releases")
	tmp := filepath.Join(rel, "."+sha+".tmp")
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	for _, a := range svc.Artifacts {
		if err := CopyTree(filepath.Join(src, a), filepath.Join(tmp, a)); err != nil {
			os.RemoveAll(tmp)
			return fmt.Errorf("artifact %s: %w", a, err)
		}
	}
	stamp := fmt.Sprint(d.Clock.Now().UnixNano())
	if err := os.WriteFile(filepath.Join(tmp, stampFile), []byte(stamp), 0o600); err != nil {
		return err
	}
	final := filepath.Join(rel, sha)
	if _, err := os.Stat(final); err == nil {
		// Same commit, same artifacts: never pull the files from under a
		// process, nor when that cannot be told (D-548); the copy there stays.
		ps, perr := d.procs()
		if pid := services.Holder(final, ps); perr != nil || pid != 0 {
			d.logf("keeper: service %s: release %s kept as it is (pid %d runs from it, or in use unknown: %v); the new copy is dropped", svc.Name, sha, pid, perr)
			return os.RemoveAll(tmp)
		}
	}
	if err := os.RemoveAll(final); err != nil {
		return err
	}
	return os.Rename(tmp, final)
}

const stampFile = services.StampFile

func CopyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		r, _ := filepath.Rel(src, p)
		to := filepath.Join(dst, r)
		info, err := e.Info()
		if err != nil {
			return err
		}
		switch {
		case e.IsDir():
			return os.MkdirAll(to, info.Mode().Perm()|0o700)
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
				return err
			}
			return os.Symlink(target, to)
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		return copyFile(p, to, info.Mode().Perm())
	})
}

// copyFile writes dst from src. The write descriptor is held under
// syscall.ForkLock so that no fork in this process can inherit it: a child
// that still holds it makes exec of the fresh copy fail with "text file busy"
// (golang/go#22315). Forks wait only while one file is being copied.
func copyFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
