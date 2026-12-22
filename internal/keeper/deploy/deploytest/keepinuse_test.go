package deploytest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:keeper-deploy-keeps-release-in-use (D-548): through the real Deployer
// and the real process table, a release a live process runs from (started
// through the current link, relative) is not pruned by later deploys, the log
// names the release and the pid, and the deploy that follows the process's
// end prunes it.
func TestKeeperDeployKeepsReleaseInUse(t *testing.T) {
	t.Parallel()
	r := New(t)
	var mu sync.Mutex
	var lines []string
	r.Dep.Logf = func(f string, a ...any) { mu.Lock(); lines = append(lines, fmt.Sprintf(f, a...)); mu.Unlock() }
	s := r.Service("svc", func(s *services.Service) { s.Keep = 1 })
	has := func(sha string) bool {
		_, err := os.Stat(filepath.Join(s.Dir, "releases", sha))
		return err == nil
	}
	deployNew := func(n int) string {
		// Distinct deploy stamps: with equal stamps prune orders by sha and a
		// release may be kept as one of the newest, with no "kept, pid" line.
		t.Helper()
		r.Clk.Advance(25 * time.Hour) // past the retention day (D-574)
		r.Put("extra", fmt.Sprint(n))
		sha := r.Commit("ok")
		if res := r.Deploy(s); res.Result != deploy.ResultOK {
			t.Fatalf("deploy %d: %+v", n, res)
		}
		return sha
	}
	first := deployNew(1)
	pid, stop := testkit.Hold(t, filepath.Join(s.Dir, "releases", first, "bin", "held"), "./current/bin/held", s.Dir)
	deployNew(2)
	deployNew(3)
	if !has(first) {
		t.Fatalf("release %s was pruned while pid %d runs from it", first, pid)
	}
	mu.Lock()
	got := strings.Join(lines, "\n")
	mu.Unlock()
	if !strings.Contains(got, first[:8]) || !strings.Contains(got, fmt.Sprint(pid)) {
		t.Fatalf("log %q does not say which release was kept and by which pid", got)
	}
	stop()
	deployNew(4)
	if has(first) {
		t.Fatalf("release %s is still there after its process ended", first)
	}
}

// test:keeper-redeploy-keeps-release-in-use (D-548): installing the same
// commit again replaces its release directory, which must not happen under a
// process that runs from it: the files it executes stay where they are.
func TestKeeperRedeployKeepsReleaseInUse(t *testing.T) {
	t.Parallel()
	r := New(t)
	s := r.Service("svc", nil)
	sha := r.Commit("ok")
	if res := r.Deploy(s); res.Result != deploy.ResultOK {
		t.Fatalf("deploy: %+v", res)
	}
	held := filepath.Join(s.Dir, "releases", sha, "bin", "held")
	testkit.Hold(t, held, "./current/bin/held", s.Dir)
	if res := r.Dep.Deploy(context.Background(), []*services.Service{s}, sha, true); len(res) != 1 {
		t.Fatalf("redeploy: %+v", res)
	}
	if _, err := os.Stat(held); err != nil {
		t.Fatalf("the release a process runs from was replaced: %v", err)
	}
}
