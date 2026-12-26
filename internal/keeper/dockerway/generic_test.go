package dockerway_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// test:docker-not-supervised (D-345, D-478): keeper starts no process for a
// docker service; stop, start and restart go to docker compose and the owner
// stop marker, never to a pid.
func TestDockerNotSupervised(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	r.commit()
	r.manual("", false)
	if _, ok, _ := supervise.ReadPid(r.svc.Dir); ok {
		t.Error("a pid file exists for a docker service")
	}
	if _, ok := supervise.ReadState(r.svc.Dir); ok {
		t.Error("a supervision state exists for a docker service")
	}
	// composeSince lists the compose commands docker saw after its n-th call.
	composeSince := func(n int) string {
		var subs []string
		for _, c := range r.dock.calls[n:] {
			if c.Args[0] == "compose" {
				subs = append(subs, strings.Join(c.Args, " "))
			}
		}
		return strings.Join(subs, "\n")
	}
	n := len(r.dock.calls)
	r.request(deploy.Request{ID: "s1", Service: "web", Stop: true})
	if got := composeSince(n); !deploy.Spec(r.svc).OwnerStopped() || !strings.Contains(got, " stop") {
		t.Errorf("stop: marker %v, compose %s", deploy.Spec(r.svc).OwnerStopped(), got)
	}
	n = len(r.dock.calls)
	r.request(deploy.Request{ID: "s2", Service: "web", Start: true})
	if got := composeSince(n); deploy.Spec(r.svc).OwnerStopped() || !strings.Contains(got, " up ") {
		t.Errorf("start: marker %v, compose %s", deploy.Spec(r.svc).OwnerStopped(), got)
	}
	n = len(r.dock.calls)
	r.request(deploy.Request{ID: "s3", Service: "web", Restart: true})
	if got := composeSince(n); !strings.Contains(got, " stop") || !strings.Contains(got, " up ") {
		t.Errorf("restart: compose %s", got)
	}
	if _, ok, _ := supervise.ReadPid(r.svc.Dir); ok {
		t.Error("a pid file exists after lifecycle commands")
	}
	if r.current() == "" {
		t.Error("current vanished")
	}
}

// test:docker-status-shows-current (D-345): foreman status names the service
// as docker and shows the version that last settled, not a pid state.
func TestDockerStatusShowsCurrent(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	m := map[string]*services.Service{"web": r.svc}
	if got := deploy.StatusText(r.home, m, ""); !strings.Contains(got, "未部署") {
		t.Errorf("before a deploy: %s", got)
	}
	sha := r.commit()
	r.manual("", false)
	got := deploy.StatusText(r.home, m, "")
	if !strings.Contains(got, sha[:8]) || !strings.Contains(got, "docker") || strings.Contains(got, "已停止") {
		t.Errorf("status: %s", got)
	}
}

// test:docker-generic-gates-apply (D-345): deploy=owner, deploy_paths, the CI
// gate and keep/prune behave for a docker service as for any other.
func TestDockerGenericGatesApply(t *testing.T) {
	t.Parallel()
	var ids atomic.Int32
	auto := func(files ...string) deploy.Request {
		return deploy.Request{ID: fmt.Sprint("auto", ids.Add(1)), Repo: "acme/web", Files: files}
	}

	t.Run("deploy owner", func(t *testing.T) {
		t.Parallel()
		r := newRig(t, func(s *services.Service) { s.Deploy = "owner" })
		r.commit()
		r.request(auto("app/main.txt"))
		if len(r.dock.composeCalls()) != 0 {
			t.Fatal("an owner service was deployed automatically")
		}
		r.manual("", false)
		if r.current() == "" {
			t.Errorf("the owner's own deploy did not run: %s", r.notices())
		}
	})
	t.Run("deploy paths", func(t *testing.T) {
		t.Parallel()
		r := newRig(t, func(s *services.Service) { s.DeployPaths = []string{"app/**"} })
		r.commit()
		r.manual("", false)
		n := len(r.dock.composeCalls())
		if err := os.WriteFile(filepath.Join(r.remote, "README.md"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, r.remote, "add", "-A")
		runGit(t, r.remote, "commit", "-q", "-m", "docs")
		r.request(auto("README.md"))
		if len(r.dock.composeCalls()) != n {
			t.Fatal("a change outside deploy_paths deployed")
		}
		r.commit()
		r.request(auto("app/main.txt"))
		if len(r.dock.composeCalls()) == n {
			t.Errorf("a change inside deploy_paths did not deploy: %s", r.notices())
		}
	})
	t.Run("hold paths", func(t *testing.T) {
		t.Parallel()
		r := newRig(t, func(s *services.Service) { s.DeployHoldPaths = []string{"db/**"} })
		r.commit()
		r.manual("", false)
		n := len(r.dock.composeCalls())
		r.commit()
		r.request(auto("db/migrations/1.sql"))
		if len(r.dock.composeCalls()) != n {
			t.Error("a change in deploy_hold_paths deployed without the owner")
		}
	})
	t.Run("ci gate", func(t *testing.T) {
		t.Parallel()
		r := newRig(t, nil)
		green := false
		r.dep.Gate = func(context.Context, *services.Service, string) (bool, string) { return green, "CI 未通过" }
		r.commit()
		r.request(auto("app/main.txt"))
		if len(r.dock.composeCalls()) != 0 {
			t.Fatal("deployed before CI was green")
		}
		green = true
		r.request(deploy.Request{ID: "again", Service: "web", Manual: true})
		if r.current() == "" {
			t.Errorf("not deployed once green: %s", r.notices())
		}
	})
	t.Run("keep prunes old releases", func(t *testing.T) {
		t.Parallel()
		r := newRig(t, func(s *services.Service) { s.Keep = 1 })
		a := r.commit()
		r.manual("", false)
		r.clk.Advance(25 * time.Hour) // past the retention day (D-574)
		b := r.commit()
		r.manual("", false)
		r.clk.Advance(25 * time.Hour) // past the retention day (D-574)
		c := r.commit()
		r.manual("", false)
		r.clk.Advance(25 * time.Hour) // past the retention day (D-574)
		rel := filepath.Join(r.svc.Dir, "releases")
		if _, err := os.Stat(filepath.Join(rel, a)); err == nil {
			t.Error("the oldest release survived keep=1")
		}
		for _, sha := range []string{b, c} {
			if _, err := os.Stat(filepath.Join(rel, sha)); err != nil {
				t.Errorf("release %s (current or the previous good one) was pruned", sha[:7])
			}
		}
	})
}

// test:docker-lifecycle-needs-release (D-478): stop, restart and logs of a
// docker service that was never deployed say so in Chinese and call no docker.
func TestDockerLifecycleNeedsRelease(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	if err := r.way.Stop(context.Background(), r.svc); err == nil || !strings.Contains(err.Error(), "还没有部署") {
		t.Errorf("stop: %v", err)
	}
	if err := r.way.Restart(context.Background(), r.svc); err == nil || !strings.Contains(err.Error(), "还没有部署") {
		t.Errorf("restart: %v", err)
	}
	if _, err := r.way.Logs(context.Background(), r.svc, 5, time.Time{}); err == nil || !strings.Contains(err.Error(), "还没有部署") {
		t.Errorf("logs: %v", err)
	}
	if len(r.dock.calls) != 0 {
		t.Errorf("docker was called: %v", r.dock.calls)
	}
}
