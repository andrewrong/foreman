package keepercmd_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/cli/clitest"
	"github.com/andrewrong/foreman/internal/cli/keepercmd"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

const stalled = "keeper 检查停滞"

const stallServices = `
[services.db]
way = "docker"
repo = "acme/foreman"

[services.web]
way = "host"
repo = "acme/foreman"
build = ["true"]
artifacts = ["bin"]
run = ["./bin/web"]
busy_check = ["sh", "-c", "[ -e idle ] || exit 75"]
`

// realKeeper is the keeper as `foreman keeper` wires it, on a fake clock and
// without the round's docker calls; db was last seen running.
func realKeeper(t *testing.T) (string, *clock.Fake, *deploy.Keeper) {
	t.Helper()
	home := clitest.KeeperHome(t, stallServices)
	clk := clock.NewFake(time.Date(2026, 12, 26, 3, 18, 0, 0, time.Local))
	all, eff, err := keepercmd.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	supervise.WriteDocker(all["db"].Dir, supervise.DockerState{State: supervise.DockerRunning, Since: clk.Now()})
	k, err := keepercmd.NewKeeper(home, clk, io.Discard, all, eff)
	if err != nil {
		t.Fatal(err)
	}
	k.DockerWatch = func(context.Context, []*services.Service) {}
	return home, clk, k
}

func poll(t *testing.T, k *deploy.Keeper) {
	t.Helper()
	if err := k.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func line(out, service string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), service+" ") {
			return l
		}
	}
	return ""
}

func wantCurrent(t *testing.T, out string) {
	t.Helper()
	if strings.Contains(out, stalled) || strings.Contains(out, "最后已知") || !strings.Contains(line(out, "db"), "运行中") {
		t.Errorf("want current states, no stall note:\n%s", out)
	}
}

func wantStalled(t *testing.T, out, last string) {
	t.Helper()
	if !strings.Contains(out, stalled) || !strings.Contains(out, last) || !strings.Contains(line(out, "db"), "最后已知：运行中") || !strings.Contains(line(out, "web"), "最后已知：") {
		t.Errorf("want stall note with %q and states marked last known:\n%s", last, out)
	}
}

// test:keeper-status-shows-stalled-round (D-628): a round that hangs (docker
// not answering) is said plainly, and status is normal again once rounds end.
func TestKeeperStatusShowsStalledRound(t *testing.T) {
	t.Parallel()
	home, clk, k := realKeeper(t)
	clitest.HoldKeeperLock(t, home)
	poll(t, k)
	clk.Advance(5 * time.Second)
	wantCurrent(t, keepercmd.Status(home, clk))
	var during string
	k.DockerWatch = func(context.Context, []*services.Service) {
		clk.Advance(5*time.Hour + 40*time.Minute)
		during = keepercmd.Status(home, clk)
	}
	poll(t, k)
	wantStalled(t, during, "12-26 03:18")
	wantCurrent(t, keepercmd.Status(home, clk))
}

// test:keeper-status-first-round-hung (D-628): a keeper that never finishes
// its first round is reported too.
func TestKeeperStatusFirstRoundHung(t *testing.T) {
	t.Parallel()
	home, clk, k := realKeeper(t)
	clitest.HoldKeeperLock(t, home)
	ctx, cancel := context.WithCancel(context.Background())
	var early, during string
	k.DockerWatch = func(context.Context, []*services.Service) {
		early = keepercmd.Status(home, clk)
		clk.Advance(time.Hour)
		during = keepercmd.Status(home, clk)
		cancel()
	}
	if err := k.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	wantCurrent(t, early)
	wantStalled(t, during, "启动后还没有完成过一轮")
}

// test:keeper-status-unchanged-without-evidence (D-628): no round file (an
// older keeper) and a keeper that is not running keep the old output.
func TestKeeperStatusUnchangedWithoutEvidence(t *testing.T) {
	t.Parallel()
	home, clk, _ := realKeeper(t)
	clitest.HoldKeeperLock(t, home)
	clk.Advance(24 * time.Hour)
	wantCurrent(t, keepercmd.Status(home, clk))

	stopped, clk2, k := realKeeper(t)
	poll(t, k)
	clk2.Advance(24 * time.Hour)
	wantCurrent(t, keepercmd.Status(stopped, clk2))
}

// busy queues what and returns status as read while the keeper waits for web
// to be idle, after each of the given further waits.
func busy(t *testing.T, what func(home string) error, waits ...time.Duration) []string {
	t.Helper()
	home, clk, k := realKeeper(t)
	clitest.HoldKeeperLock(t, home)
	poll(t, k)
	dir := filepath.Join(home, "services", "web")
	if err := os.MkdirAll(filepath.Join(dir, "releases", "abc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("releases", "abc"), filepath.Join(dir, "current")); err != nil {
		t.Fatal(err)
	}
	var seen []string
	k.Dep.Wait = func(context.Context, time.Duration) error {
		for _, w := range waits {
			clk.Advance(w)
			seen = append(seen, keepercmd.Status(home, clk))
		}
		return errors.New("enough")
	}
	if err := what(home); err != nil {
		t.Fatal(err)
	}
	poll(t, k)
	if len(seen) != len(waits) {
		t.Fatalf("the keeper never waited: %d", len(seen))
	}
	wantCurrent(t, keepercmd.Status(home, clk))
	return seen
}

// test:keeper-status-long-deploy-not-stalled (D-628): a deploy in progress
// blocks the round legitimately, but not beyond the longest it may take.
func TestKeeperStatusLongDeployNotStalled(t *testing.T) {
	t.Parallel()
	seen := busy(t, func(home string) error { return keepercmd.RequestDeploy(home, "web", "", false) },
		40*time.Minute, 3*time.Hour)
	wantCurrent(t, seen[0])
	wantStalled(t, seen[1], "12-26 03:18")
}

// test:keeper-status-long-restart-not-stalled (D-628, D-631): neither a restart
// parked on a busy service nor a slow restart itself is a stall,
// up to the longest it may take.
func TestKeeperStatusLongRestartNotStalled(t *testing.T) {
	t.Parallel()
	home, clk, k := realKeeper(t)
	clitest.HoldKeeperLock(t, home)
	poll(t, k)
	dir := filepath.Join(home, "services", "web")
	bin := filepath.Join(dir, "releases", "abc", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "web"), []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("releases", "abc"), filepath.Join(dir, "current")); err != nil {
		t.Fatal(err)
	}
	var seen []string
	k.Dep.Wait = func(context.Context, time.Duration) error {
		if seen != nil {
			return errors.New("enough")
		}
		for _, w := range []time.Duration{40 * time.Minute, 3 * time.Hour} {
			clk.Advance(w)
			seen = append(seen, keepercmd.Status(home, clk))
		}
		return errors.New("enough")
	}
	if err := keepercmd.RequestRestart(home, "web"); err != nil {
		t.Fatal(err)
	}
	poll(t, k) // busy: parked, the loop goes on
	clk.Advance(50 * time.Minute)
	poll(t, k)
	parked := keepercmd.Status(home, clk)
	wantCurrent(t, parked)
	if seen != nil || !strings.Contains(line(parked, "web"), "手动重启 abc等待中") {
		t.Fatalf("not parked:\n%s", parked)
	}
	if err := os.WriteFile(filepath.Join(dir, "idle"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Minute)
	poll(t, k) // idle: restarts, and the start takes long
	if len(seen) != 2 {
		t.Fatalf("the restart never ran: %d", len(seen))
	}
	wantCurrent(t, seen[0])
	wantStalled(t, seen[1], "12-26 04:08")
	wantCurrent(t, keepercmd.Status(home, clk))
}
