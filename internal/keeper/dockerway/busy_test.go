package dockerway_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/dockerway"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// busyRig is a docker service whose busy_check says busy while the flag file
// exists. duringBuild runs inside every compose build, the slow step during
// which real work can start; ups records, for each compose up, whether the
// service was busy when docker was told to replace the container.
type busyRig struct {
	*rig
	flag        string
	duringBuild func()
	ups         []bool
	merges      int
}

func newBusyRig(t *testing.T) *busyRig {
	t.Helper()
	b := &busyRig{flag: filepath.Join(t.TempDir(), "busy"), duringBuild: func() {}}
	b.rig = newRig(t, func(s *services.Service) {
		s.BusyCheck = []string{"sh", "-c", `test ! -e "$0" || exit 75`, b.flag}
	})
	b.dep.Wait = func(_ context.Context, d time.Duration) error { b.clk.Advance(d); return nil }
	b.dock.compose = func(_ context.Context, sub string, _ dockerway.Cmd) (string, error) {
		if sub == "build" {
			b.duringBuild()
		}
		if strings.HasPrefix(sub, "up") {
			_, err := os.Stat(b.flag)
			b.ups = append(b.ups, err == nil)
		}
		return "", nil
	}
	return b
}

func (b *busyRig) busy(on bool) {
	b.t.Helper()
	err := os.Remove(b.flag)
	if on {
		err = os.WriteFile(b.flag, nil, 0o600)
	}
	if err != nil && !os.IsNotExist(err) {
		b.t.Fatal(err)
	}
}

// merged is an automatic deploy of sha: a request that names the repository.
func (b *busyRig) merged(sha string) {
	b.t.Helper()
	b.merges++
	b.request(deploy.Request{ID: fmt.Sprint("merge", b.merges), Repo: "acme/web", SHA: sha, Files: []string{"app/main.txt"}})
}

// since is the compose subcommands docker received after the first n.
func (b *busyRig) since(n int) []string {
	var out []string
	for _, c := range b.dock.composeCalls()[n:] {
		out = append(out, subOf(c))
	}
	return out
}

func (b *busyRig) poll(after time.Duration) {
	b.t.Helper()
	b.clk.Advance(after)
	if err := b.keeper.Poll(context.Background()); err != nil {
		b.t.Fatal(err)
	}
}

func (b *busyRig) file(parts ...string) string {
	raw, _ := os.ReadFile(filepath.Join(append([]string{b.svc.Dir}, parts...)...))
	return string(raw)
}

// test:keeper-docker-busy-recheck-defers (D-724): a service that became busy
// during the image build is not switched under; the deploy waits, is no
// failure, and goes out once the service is idle.
func TestKeeperDockerBusyRecheckDefers(t *testing.T) {
	t.Parallel()
	b := newBusyRig(t)
	first := b.commit()
	b.manual(first, false)
	n, told := len(b.dock.composeCalls()), b.notices()
	records := b.file("deploy.jsonl")

	second := b.commit()
	b.duringBuild = func() { b.busy(true) }
	b.merged(second)
	if got := b.since(n); !slices.Equal(got, []string{"build"}) {
		t.Fatalf("docker received %v for a busy service, want the build only", got)
	}
	if deploy.CurrentSHA(b.svc) != first || b.notices() != told || b.file("deploy.jsonl") != records {
		t.Fatalf("a deferral is not a failure: current %q, notices %q, records %q", deploy.CurrentSHA(b.svc), b.notices(), b.file("deploy.jsonl"))
	}
	if p := b.file("run", "pending.json"); !strings.Contains(p, "服务正忙（busy_check）") {
		t.Fatalf("pending: %q", p)
	}

	b.duringBuild = func() {}
	b.busy(false)
	n = len(b.dock.composeCalls())
	b.poll(deploy.RetryEvery) // no cooldown: the next retry deploys
	if got := b.since(n); !slices.Equal(got, []string{"build", "up -d"}) || deploy.CurrentSHA(b.svc) != second {
		t.Fatalf("retry once idle: %v, current %q", got, deploy.CurrentSHA(b.svc))
	}
}

// test:keeper-docker-busy-max-from-first-busy (D-724): busy_max runs from the
// first time the service was found busy; later builds and rechecks neither
// restart it nor announce it twice.
func TestKeeperDockerBusyMaxFromFirstBusy(t *testing.T) {
	t.Parallel()
	for _, idleAtRetry := range []bool{false, true} {
		b := newBusyRig(t)
		sha := b.commit()
		if idleAtRetry {
			b.busy(true) // found busy before the build, at minute 0
			b.merged(sha)
			b.busy(false)
			b.duringBuild = func() { b.clk.Advance(20 * time.Minute); b.busy(true) }
			b.poll(50 * time.Minute)
		} else {
			b.duringBuild = func() { b.clk.Advance(20 * time.Minute); b.busy(true) }
			b.merged(sha) // first busy after the build
			b.poll(30 * time.Minute)
			if len(b.ups) != 0 {
				t.Fatalf("up -d before busy_max: %v, %q", b.ups, b.notices())
			}
			b.poll(30 * time.Minute)
		}
		if !slices.Equal(b.ups, []bool{true}) || deploy.CurrentSHA(b.svc) != sha {
			t.Fatalf("idleAtRetry=%v: not deployed at busy_max: %v, current %q", idleAtRetry, b.ups, deploy.CurrentSHA(b.svc))
		}
		if c := strings.Count(b.notices(), "忙了"); c != 1 {
			t.Fatalf("idleAtRetry=%v: busy_max announced %d times: %q", idleAtRetry, c, b.notices())
		}
	}
}

// test:keeper-docker-manual-deploy-waits-idle (D-724): the owner's own deploy
// of a docker service waits for an idle service before the build and again
// just before up -d, at most busy_max.
func TestKeeperDockerManualDeployWaitsIdle(t *testing.T) {
	t.Parallel()
	for _, endsAfter := range []int{3, 0} { // 0: busy for ever
		b := newBusyRig(t)
		waits := 0
		b.dep.Wait = func(_ context.Context, d time.Duration) error {
			b.clk.Advance(d)
			if waits++; waits == endsAfter {
				b.busy(false)
			}
			return nil
		}
		b.duringBuild = func() { b.busy(true) }
		sha := b.commit()
		start := b.clk.Now()
		b.manual(sha, false)
		wantBusy := endsAfter == 0
		if !slices.Equal(b.ups, []bool{wantBusy}) || deploy.CurrentSHA(b.svc) != sha || waits == 0 {
			t.Fatalf("endsAfter=%d: busy at up -d %v, waits %d, current %q", endsAfter, b.ups, waits, deploy.CurrentSHA(b.svc))
		}
		if max := strings.Contains(b.notices(), "忙了 1 小时，按上限照常部署"); max != wantBusy || (wantBusy && b.clk.Now().Sub(start) < time.Hour) {
			t.Fatalf("endsAfter=%d: waited %s, notices %q", endsAfter, b.clk.Now().Sub(start), b.notices())
		}
	}
}
