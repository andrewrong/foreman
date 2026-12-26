package deploytest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// test:keeper-build-env-hermetic (D-417): the build process gets no GOROOT,
// GOBIN, MISE_* from the keeper's own env, and GOTOOLCHAIN=local; it runs under
// `mise exec --`; a go.mod toolchain line that differs from mise only warns.
func TestKeeperBuildEnvHermetic(t *testing.T) {
	t.Parallel()
	r := New(t)
	dump := r.File("build.env")
	s := r.Service("svc", func(s *services.Service) { s.Build = append(s.Build[:2:2], s.Build[2]+" && env > "+dump) })
	r.Dep.Environ = func() []string {
		return []string{"HOME=/h", "GOROOT=/old/go", "GOBIN=/b", "GOTOOLCHAIN=go1.99", "MISE_DATA_DIR=/m", "__MISE_DIFF=x", "PATH=/usr/bin:/bin"}
	}
	r.Put("mise.toml", "[tools]\ngo = \"1.26.10\"\n")
	r.Put("go.mod", "module m\n\ngo 1.25.0\n\ntoolchain go1.26.12\n")
	r.Commit("ok")
	if res := r.Deploy(s); res.Result != deploy.ResultOK {
		t.Fatalf("deploy: %+v", res)
	}
	env := Read(dump)
	for _, bad := range []string{"GOROOT=", "GOBIN=", "MISE_", "go1.99"} {
		if strings.Contains(env, bad) {
			t.Fatalf("the build inherited %q:\n%s", bad, env)
		}
	}
	if !strings.Contains(env, "GOTOOLCHAIN=local\n") || !strings.Contains(env, "HOME=/h\n") {
		t.Fatalf("build env:\n%s", env)
	}
	if argv := Read(r.File("mise.argv")); !strings.HasPrefix(argv, "exec -- ") || !strings.Contains(r.Notices(), "toolchain go1.26.12") {
		t.Fatalf("mise argv %q, notices %q", argv, r.Notices())
	}
}

// test:keeper-build-refusals (D-417): before any build runs, a host service is
// refused for no mise.toml, a pinned PATH=, or a mise go older than go.mod;
// each refusal is permanent, nothing is switched, and another service of the
// same repository still deploys.
func TestKeeperBuildRefusals(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, mise, gomod, pin, want string }{
		{"no mise.toml", "", "", "", "mise.toml"},
		{"pinned PATH", "[tools]\n", "", "PATH=/x/go/bin", "PATH="},
		{"go too old", "[tools]\ngo = \"1.26.10\"\n", "module m\ngo 1.27.1\n", "", "go.mod"},
	} {
		r := New(t)
		bad := r.Service("bad", func(s *services.Service) {
			if c.pin != "" {
				s.Build = append([]string{"/usr/bin/env", c.pin}, s.Build...)
			}
		})
		r.Put("go.mod", c.gomod)
		r.Put("mise.toml", c.mise)
		r.Commit("ok")
		if c.mise == "" {
			Git(t, r.Remote, "rm", "-q", "mise.toml")
			Git(t, r.Remote, "commit", "-q", "-m", "drop mise.toml")
		}
		res := r.Deploy(bad)
		if res.Result != deploy.ResultFailed || res.Transient || !res.NotSwitched || !strings.Contains(res.Detail, c.want) || r.Builds() != 0 {
			t.Fatalf("%s: %+v builds=%d", c.name, res, r.Builds())
		}
		if c.pin != "" { // a pinned build is that service's config error only
			if res := r.Deploy(r.Service("ok", nil)); res.Result != deploy.ResultOK {
				t.Fatalf("a service without the fault: %+v", res)
			}
		}
	}
}

// test:keeper-status-deploying-over-failure (D-417): while a deploy runs, the
// status says "部署中", not the failure text of the earlier attempt.
func TestKeeperStatusDeployingOverFailure(t *testing.T) {
	t.Parallel()
	r := New(t)
	s := r.Service("svc", nil)
	m := map[string]*services.Service{"svc": s}
	k := &deploy.Keeper{Home: r.Home, Clock: r.Clk, Dep: r.Dep, Sup: r.Sup, Notify: func(string) {},
		Services: func() (map[string]*services.Service, error) { return m, nil }}
	line := func() string {
		for _, l := range strings.Split(deploy.StatusText(r.Home, m, ""), "\n") {
			if strings.HasPrefix(strings.TrimSpace(l), "svc ") {
				return l
			}
		}
		return ""
	}
	good := s.Build
	s.Build = []string{"sh", "-c", "exit 2"}
	r.Commit("ok")
	retry := func() {
		if err := deploy.Enqueue(r.Home, deploy.Request{Service: "svc", Manual: true}); err != nil {
			t.Fatal(err)
		}
		if err := k.Poll(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	retry()
	s.Build = good
	var during string
	r.Dep.Wait = func(_ context.Context, d time.Duration) error {
		if during == "" {
			during = line()
		}
		r.Clk.Advance(d)
		return nil
	}
	retry()
	if !strings.Contains(during, "部署中") || strings.Contains(during, "部署失败") {
		t.Fatalf("status during the deploy: %q", during)
	}
}
