package deploy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// SelfName is the service name under which keeper runs foremand.
const SelfName = "foreman"

// SelfRef is the branch foreman deploys itself from: the CI-green head of
// dev/v1, never main (keeper.yaml foreman_self).
const SelfRef = "dev/v1"

// SelfArtifacts is what a release of foreman holds. The deploying keeper is the
// previous version, so its copy is the floor; the new binary's is the truth (D-525).
func SelfArtifacts() []string { return []string{"bin/foreman", "skills"} }

// Self is the built-in declaration of foremand as a service. It is declared
// like any other: its health and lifecycle are the HTTP endpoints foremand
// serves on listen (runtime.toml api.listen, D-140), settled for 60 seconds.
func Self(home, repo, listen string) *services.Service {
	s := &services.Service{
		Name: SelfName, Way: "host", Repo: repo, Ref: SelfRef,
		Build:     []string{"go", "build", "-o", "bin/foreman", "./cmd/foreman"},
		Artifacts: SelfArtifacts(), // moves and rolls back with the binary (D-522)
		Run:       []string{"./bin/foreman", "daemon"},
		Health:    "http://" + listen + "/health", Lifecycle: "http://" + listen + "/lifecycle",
		Boot: true, Deploy: "auto", ShareBuild: true,
		SettleWaitS: "60s", SettleEveryS: "5s", SettleOK: 3,
	}
	if err := s.Finish(home); err != nil {
		panic(err) // the declaration above is constant; listen was validated by config
	}
	return s
}

// SelfHooks adds the one thing that is specific to foreman: a new release is
// selfchecked with `foreman version` before it is switched in.
func SelfHooks(d *Deployer, s *services.Service) {
	if d.Check == nil {
		d.Check = map[string]func(context.Context, string) error{}
	}
	if d.ConfigCheck == nil {
		d.ConfigCheck = map[string]func(context.Context, string) error{}
	}
	d.ConfigCheck[s.Name] = func(ctx context.Context, release string) error {
		return ConfigCheckBin(d.Home)(ctx, filepath.Join(release, "bin", "foreman"))
	}
	d.Check[s.Name] = func(ctx context.Context, release string) error {
		bin := filepath.Join(release, "bin", "foreman")
		// D-525: the new binary completes its own release (exit 2: it predates this).
		if err := d.runBin(ctx, bin, 2, "release", "assemble", "--src", d.workspaceDir(s.Repo), release); err != nil {
			return err
		}
		return d.runBin(ctx, bin, 0, "version")
	}
}

// runBin runs bin with args, retrying ETXTBSY; an exit with code ok (never 0) counts as success.
func (d *Deployer) runBin(ctx context.Context, bin string, ok int, args ...string) error {
	out, err := d.retryTextBusy(ctx, func() ([]byte, error) { return exec.CommandContext(ctx, bin, args...).CombinedOutput() })
	var ee *exec.ExitError
	if err == nil || errors.As(err, &ee) && ee.ExitCode() == ok {
		return nil
	}
	return fmt.Errorf("foreman %s: %w: %s", args[0], err, tail(string(out), 200))
}

// retryTextBusy runs run, retrying a few times while exec fails with ETXTBSY.
// install copies the binary in-process just before it is selfchecked, and a
// concurrent fork elsewhere in the process can briefly inherit the write fd
// (golang/go#22315), so the first exec of a fresh copy may see "text file busy".
func (d *Deployer) retryTextBusy(ctx context.Context, run func() ([]byte, error)) ([]byte, error) {
	for i := 0; ; i++ {
		out, err := run()
		if err == nil || !errors.Is(err, syscall.ETXTBSY) || i == 4 {
			return out, err
		}
		if werr := d.wait(ctx, 50*time.Millisecond<<i); werr != nil {
			return out, err
		}
	}
}

// ErrConfigUnverifiable: the release has no config check subcommand, so it is
// neither accepted nor rejected (D-307).
var ErrConfigUnverifiable = errors.New("无法验证现行配置")

// ConfigCheckBin returns the check that bin (a foreman binary) accepts the
// live config of home: it runs `bin config check` with FOREMAN_HOME (D-307).
// A non-zero exit refuses with the binary's own reason; exit 2 is usage, so a
// release that predates the subcommand cannot be verified: the error wraps
// ErrConfigUnverifiable and callers go ahead as before, telling the owner.
func ConfigCheckBin(home string) func(ctx context.Context, bin string) error {
	return func(ctx context.Context, bin string) error {
		cmd := exec.CommandContext(ctx, bin, "config", "check")
		cmd.Env = append(os.Environ(), "FOREMAN_HOME="+home)
		out, err := cmd.CombinedOutput()
		if err == nil {
			return nil
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 2 {
			return fmt.Errorf("%w（该版本没有 config check 子命令）：%s", ErrConfigUnverifiable, tail(string(out), 200))
		}
		return fmt.Errorf("config check: %w: %s", err, tail(string(out), 300))
	}
}

// SourceFetchBin returns the Deployer.Fetch hook that runs
// `<bin> source fetch <repo> --dir <dir>` with FOREMAN_HOME (D-332). The
// foreman process finds the GitHub token itself; the keeper passes no secret
// and reads none. Output is kept only as a tail in the error.
func SourceFetchBin(home, bin string) func(ctx context.Context, repo, dir string) error {
	return func(ctx context.Context, repo, dir string) error {
		cmd := exec.CommandContext(ctx, bin, "source", "fetch", repo, "--dir", dir)
		cmd.Env = append(os.Environ(), "FOREMAN_HOME="+home)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("foreman source fetch %s: %w: %s", repo, err, tail(string(out), 400))
		}
		return nil
	}
}

// refuseRollback is why a rollback of s to release sha must not happen: the
// release rejects the live config (D-307). "" means go ahead.
func (d *Deployer) refuseRollback(ctx context.Context, s *services.Service, sha string) string {
	chk := d.ConfigCheck[s.Name]
	if chk == nil {
		return ""
	}
	if err := chk(ctx, filepath.Join(s.Dir, "releases", sha)); errors.Is(err, ErrConfigUnverifiable) {
		d.notify("服务 %s：回滚目标 %s 无法验证是否接受现行配置，照常回滚：%v", s.Name, short(sha), err)
	} else if err != nil {
		return "版本 " + short(sha) + " 不接受现行配置：" + err.Error()
	}
	return ""
}
