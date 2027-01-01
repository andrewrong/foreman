package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// shipFake stands in for dockerway: it "ships" by creating the release dir.
type shipFake struct{ dir string }

func (f shipFake) Recreate(context.Context, *services.Service) error { return nil }
func (f shipFake) Stop(context.Context, *services.Service) error     { return nil }
func (f shipFake) Restart(context.Context, *services.Service) error  { return nil }

func (f shipFake) Ship(_ context.Context, _ *services.Service, _, sha, _ string, _ bool, _ func(context.Context) error) (bool, error) {
	return false, os.MkdirAll(filepath.Join(f.dir, "releases", sha), 0o755)
}

// test:keeper-docker-deploy-reports-live (D-416): a good deploy of a docker
// service reports the deployed commit and its history to foremand like a host
// service does; before, only host deploys told it, so every requirement of a
// docker service stayed "merged, not live" for ever.
func TestKeeperDockerDeployReportsLive(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := &services.Service{Name: "svc", Way: "docker", Repo: "acme/app", Dir: filepath.Join(r.home, "services", "svc"), Deploy: "auto"}
	if err := s.Finish(r.home); err != nil {
		t.Fatal(err)
	}
	r.dep.Docker = shipFake{dir: s.Dir}
	f := &liveFake{titles: []string{"加入重试"}}
	r.dep.Live = f.live
	first := r.commit("ok")
	res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", true))
	if res.Result != ResultOK {
		t.Fatalf("deploy: %+v", res)
	}
	if f.n() != 1 || f.calls[0].commit != first || f.calls[0].repo != "acme/app" || !strings.Contains(strings.Join(f.calls[0].history, " "), first) {
		t.Fatalf("live calls: %+v", f.calls)
	}
	if n := r.notices(); strings.Count(n, "已上线") != 1 || !strings.Contains(n, "加入重试") {
		t.Fatalf("want one notice naming the requirement: %q", n)
	}
}
