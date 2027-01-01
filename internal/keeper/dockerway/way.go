// Package dockerway deploys way = "docker" services: it exports a commit into a
// versioned release directory and drives docker compose (D-345). It never
// opens the service's env or secret files; compose reads them.
package dockerway

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// Timeouts of the compose steps, as crew had them.
const (
	DefaultBuildTimeout = 30 * time.Minute
	DefaultUpTimeout    = 5 * time.Minute
)

// Way is the docker implementation of deploy.DockerWay.
type Way struct {
	Runner Runner
	Clock  clock.Clock
	// SecretsDir is passed to compose as KEEPER_SECRETS.
	SecretsDir string
	// Probe replaces the loopback health probe (tests); default supervise.Healthy.
	Probe func(ctx context.Context, url string) bool
	// Wait pauses between settle polls; default waits on Clock.
	Wait                    func(ctx context.Context, d time.Duration) error
	BuildTimeout, UpTimeout time.Duration
}

// ImageTag is the image a commit is built as: <image>:<first 7 characters>.
func ImageTag(s *services.Service, sha string) string {
	return s.Image + ":" + sha[:min(7, len(sha))]
}

func (w *Way) wait(ctx context.Context, d time.Duration) error {
	if w.Wait != nil {
		return w.Wait(ctx, d)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-w.Clock.After(d):
		return nil
	}
}

func orDefault(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}

// compose runs docker compose for the release of sha under timeout.
func (w *Way) compose(ctx context.Context, s *services.Service, sha string, timeout time.Duration, args ...string) error {
	_, err := w.composeOut(ctx, s, sha, timeout, args...)
	return err
}

// composeOut is compose that also returns what the command printed.
func (w *Way) composeOut(ctx context.Context, s *services.Service, sha string, timeout time.Duration, args ...string) (string, error) {
	rel := filepath.Join(s.Dir, "releases", sha)
	ctx, cancel := clock.WithTimeout(ctx, w.Clock, timeout)
	defer cancel()
	full := append([]string{"compose", "-p", s.Name, "--project-directory", rel, "-f", filepath.Join(rel, s.Compose)}, args...)
	out, err := w.Runner.Run(ctx, Cmd{Dir: rel, Env: w.env(s, sha), Args: full})
	if err == nil {
		return out, nil
	}
	if errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
		return out, fmt.Errorf("docker compose %s 超过 %s：%s", args[0], timeout, tail(out, 300))
	}
	return out, fmt.Errorf("docker compose %s 失败：%v：%s", args[0], err, tail(out, 300))
}

// env is what compose is given: the service's own env first, then the keeper
// variables, which win. The CREW_* names are the docker-way migration aliases,
// kept (D-619) until the last compose files that read them have switched.
func (w *Way) env(s *services.Service, sha string) []string {
	var out []string
	keys := make([]string, 0, len(s.Env))
	for k := range s.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+s.Env[k])
	}
	img := ImageTag(s, sha)
	return append(out,
		"KEEPER_IMAGE="+img, "KEEPER_SERVICE="+s.Name, "KEEPER_SERVICE_DIR="+s.Dir, "KEEPER_SECRETS="+w.SecretsDir, "KEEPER_SHA="+sha,
		"CREW_IMAGE="+img, "CREW_SERVICE_DIR="+s.Dir, "CREW_SECRETS="+w.SecretsDir)
}

// Ship brings the compose project of s to sha. workspace is the git checkout
// to export from, prev the last version that settled ("" if none). beforeUp
// is asked after the build; its error stops before any container. On a
// failure after containers were touched it rolls back once to prev; the
// result says whether prev runs again. The current link is not touched here:
// the deployer moves it after a success.
func (w *Way) Ship(ctx context.Context, s *services.Service, workspace, sha, prev string, takeover bool, beforeUp func(context.Context) error) (rolledBack bool, err error) {
	if err := w.conflict(ctx, s, takeover); err != nil {
		return false, err
	}
	rel := filepath.Join(s.Dir, "releases", sha)
	if err := export(ctx, workspace, sha, rel); err != nil {
		return false, fmt.Errorf("导出 %s 失败：%w", sha[:min(8, len(sha))], err)
	}
	if _, err := os.Stat(filepath.Join(rel, s.Compose)); err != nil {
		return false, fmt.Errorf("提交里没有 compose 文件 %s", s.Compose)
	}
	if err := w.compose(ctx, s, sha, orDefault(w.BuildTimeout, DefaultBuildTimeout), "build"); err != nil {
		return false, err // nothing running was touched
	}
	if err := beforeUp(ctx); err != nil {
		return false, err
	}
	up := []string{"up", "-d"}
	if takeover {
		// Same image and config leave compose nothing to change but the
		// working-dir label, so it would keep the old container (D-615).
		up = append(up, "--force-recreate")
	}
	err = w.compose(ctx, s, sha, orDefault(w.UpTimeout, DefaultUpTimeout), up...)
	if err == nil && takeover {
		err = w.verifyWorkDir(ctx, s, rel)
	}
	if err == nil {
		err = w.settle(ctx, s)
	}
	if err == nil {
		return false, nil
	}
	if rerr := w.rollback(ctx, s, sha, prev); rerr != nil {
		return false, fmt.Errorf("%w；没有回滚：%v", err, rerr)
	}
	return true, err
}

// rollback starts prev again from its own release directory, without
// building, after its image is confirmed to exist.
func (w *Way) rollback(ctx context.Context, s *services.Service, failed, prev string) error {
	if prev == "" || prev == failed {
		return errors.New("没有可回滚的版本")
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "releases", prev, s.Compose)); err != nil {
		return fmt.Errorf("上一版本 %s 的 release 目录已不存在", prev[:min(8, len(prev))])
	}
	img := ImageTag(s, prev)
	if out, err := w.Runner.Run(ctx, Cmd{Args: []string{"image", "inspect", img}}); err != nil {
		return fmt.Errorf("上一版本的镜像 %s 不存在：%s", img, tail(out, 200))
	}
	if err := w.compose(ctx, s, prev, orDefault(w.UpTimeout, DefaultUpTimeout), "up", "-d", "--no-build"); err != nil {
		return err
	}
	return w.settle(ctx, s)
}

func (w *Way) healthy(ctx context.Context, url string) bool {
	if w.Probe != nil {
		return w.Probe(ctx, url)
	}
	return supervise.Healthy(ctx, url)
}
