package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

func (r *rig) put(name, body string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.remote, name), []byte(body), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// test:keeper-build-env-hermetic (D-417): the build process gets no GOROOT,
// GOBIN, MISE_* from the keeper's own env, and GOTOOLCHAIN=local; it runs under
// `mise exec --`; a go.mod toolchain line that differs from mise only warns.
func TestKeeperBuildEnvHermetic(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	dump := filepath.Join(filepath.Dir(r.home), "build.env")
	miseArgv := filepath.Join(filepath.Dir(r.home), "mise.argv")
	s := r.service("svc", func(s *services.Service) { s.Build = append(s.Build[:2:2], s.Build[2]+" && env > "+dump) })
	r.dep.Environ = func() []string {
		return []string{"HOME=/h", "GOROOT=/old/go", "GOBIN=/b", "GOTOOLCHAIN=go1.99", "MISE_DATA_DIR=/m", "__MISE_DIFF=x", "PATH=/usr/bin:/bin"}
	}
	r.put("mise.toml", "[tools]\ngo = \"1.26.10\"\n")
	r.put("go.mod", "module m\n\ngo 1.25.0\n\ntoolchain go1.26.12\n")
	r.commit("ok")
	if res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", true)); res.Result != ResultOK {
		t.Fatalf("deploy: %+v", res)
	}
	env := readFile(t, dump)
	for _, bad := range []string{"GOROOT=", "GOBIN=", "MISE_", "go1.99"} {
		if strings.Contains(env, bad) {
			t.Fatalf("the build inherited %q:\n%s", bad, env)
		}
	}
	if !strings.Contains(env, "GOTOOLCHAIN=local\n") || !strings.Contains(env, "HOME=/h\n") {
		t.Fatalf("build env:\n%s", env)
	}
	if n := r.notices(); !strings.HasPrefix(readFile(t, miseArgv), "exec -- ") || !strings.Contains(n, "toolchain go1.26.12") {
		t.Fatalf("mise argv %q, notices %q", readFile(t, miseArgv), n)
	}
}

// test:keeper-build-refusals (D-417): before any build runs, a host service is
// refused for no mise.toml, a pinned PATH=, or a mise go older than go.mod;
// each refusal is permanent and nothing was switched.
func TestKeeperBuildRefusals(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, mise, gomod, pin, want string }{
		{"no mise.toml", "", "", "", "mise.toml"},
		{"pinned PATH", "[tools]\n", "", "PATH=/x/go/bin", "PATH="},
		{"go too old", "[tools]\ngo = \"1.26.10\"\n", "module m\ngo 1.27.1\n", "", "go.mod"},
	} {
		r := newRig(t)
		bad := r.service("bad", func(s *services.Service) {
			if c.pin != "" {
				s.Build = append([]string{"/usr/bin/env", c.pin}, s.Build...)
			}
		})
		r.put("go.mod", c.gomod)
		r.put("mise.toml", c.mise)
		r.commit("ok")
		if c.mise == "" {
			runGit(t, r.remote, "rm", "-q", "mise.toml")
			runGit(t, r.remote, "commit", "-q", "-m", "drop mise.toml")
		}
		res := one(t, r.dep.Deploy(context.Background(), []*services.Service{bad}, "", true))
		if res.Result != ResultFailed || res.Transient || !res.NotSwitched || !strings.Contains(res.Detail, c.want) || r.builds() != 0 {
			t.Fatalf("%s: %+v builds=%d", c.name, res, r.builds())
		}
	}
}

// test:keeper-status-deploying-over-failure (D-417): while a deploy runs, the
// status says "部署中", not the failure text of the earlier attempt.
func TestKeeperStatusDeployingOverFailure(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", nil)
	k, _ := newKeeper(r, s)
	m := map[string]*services.Service{"svc": s}
	good := s.Build
	s.Build = []string{"sh", "-c", "exit 2"}
	r.commit("ok")
	retry := func() {
		if err := Enqueue(r.home, Request{Service: "svc", Manual: true}); err != nil {
			t.Fatal(err)
		}
		poll(t, k)
	}
	retry()
	s.Build = good
	var during string
	r.dep.Wait = func(_ context.Context, d time.Duration) error {
		if during == "" {
			during = line(StatusText(r.home, m), "svc")
		}
		r.clk.Advance(d)
		return nil
	}
	retry()
	if !strings.Contains(during, "部署中") || strings.Contains(during, "部署失败") {
		t.Fatalf("status during the deploy: %q", during)
	}
}
