package deploy

import (
	"context"
	"errors"
	"fmt"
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

// Self is the built-in declaration of foremand as a service. It is declared
// like any other: its health and lifecycle are the HTTP endpoints foremand
// serves on listen (runtime.toml api.listen, D-140), settled for 60 seconds.
func Self(home, repo, listen string) *services.Service {
	s := &services.Service{
		Name: SelfName, Way: "host", Repo: repo, Ref: SelfRef,
		Build:     []string{"go", "build", "-o", "bin/foreman", "./cmd/foreman"},
		Artifacts: []string{"bin/foreman"},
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
	d.Check[s.Name] = func(ctx context.Context, release string) error {
		bin := filepath.Join(release, "bin", "foreman")
		run := func() ([]byte, error) { return exec.CommandContext(ctx, bin, "version").CombinedOutput() }
		if out, err := d.retryTextBusy(ctx, run); err != nil {
			return fmt.Errorf("foreman version: %w: %s", err, tail(string(out), 200))
		}
		return nil
	}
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
