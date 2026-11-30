package deploy

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// SelfName is the service name under which keeper runs foremand.
const SelfName = "foreman"

// SelfRef is the branch foreman deploys itself from: the CI-green head of
// dev/v1, never main (keeper.yaml foreman_self).
const SelfRef = "dev/v1"

// Self is the built-in declaration of foremand as a service. Its health is
// `foreman status` (see SelfHooks), settled for 60 seconds.
func Self(home, repo string) *services.Service {
	s := &services.Service{
		Name: SelfName, Way: "host", Repo: repo, Ref: SelfRef,
		Build:     []string{"go", "build", "-o", "bin/foreman", "./cmd/foreman"},
		Artifacts: []string{"bin/foreman"},
		Run:       []string{"./bin/foreman", "daemon"},
		Boot:      true, Deploy: "auto", ShareBuild: true,
		SettleWaitS: "60s", SettleEveryS: "5s", SettleOK: 3,
	}
	if err := s.Finish(home); err != nil {
		panic(err) // the declaration above is constant
	}
	return s
}

var sessionsRe = regexp.MustCompile(`sessions \((\d+) running\)`)

// SelfHooks makes `foreman status` of the current release the health probe of
// s, waits for it to report no running sessions before the switch, and
// selfchecks a new release with `foreman version` before it is switched in.
func SelfHooks(d *Deployer, s *services.Service) {
	bin := func(dir string) string { return filepath.Join(dir, "bin", "foreman") }
	status := func(ctx context.Context) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin(filepath.Join(s.Dir, "current")), "status")
		cmd.Env = append(os.Environ(), "KEEPER_SERVICE_DIR="+s.Dir)
		out, err := cmd.Output()
		return string(out), err
	}
	if d.Probes == nil {
		d.Probes, d.Busy, d.Check = map[string]func(context.Context) bool{}, map[string]func(context.Context) (bool, error){},
			map[string]func(context.Context, string) error{}
	}
	if d.Drain == nil {
		d.Drain = map[string]bool{}
	}
	d.Drain[s.Name] = true // D-139: build while busy, drain, then switch
	d.Probes[s.Name] = func(ctx context.Context) bool { _, err := status(ctx); return err == nil }
	d.Busy[s.Name] = func(ctx context.Context) (bool, error) {
		out, err := status(ctx)
		if err != nil { // not running or not answering: nothing to wait for
			return false, nil
		}
		m := sessionsRe.FindStringSubmatch(out)
		if m == nil {
			return false, nil
		}
		n, _ := strconv.Atoi(m[1])
		return n > 0, nil
	}
	d.Check[s.Name] = func(ctx context.Context, release string) error {
		if out, err := exec.CommandContext(ctx, bin(release), "version").CombinedOutput(); err != nil {
			return fmt.Errorf("foreman version: %w: %s", err, tail(string(out), 200))
		}
		return nil
	}
}
