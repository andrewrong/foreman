package dockerway_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/dockerway"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// fakeC is one container the fake docker reports.
type fakeC struct {
	Name, State, Health, WorkDir string
	Restarts                     int
}

// fakeDocker stands in for the docker CLI: it records every call, lists the
// containers it was told about and, by default, "creates" a running container
// from the working directory of every compose up.
type fakeDocker struct {
	mu       sync.Mutex
	calls    []dockerway.Cmd
	cs       []fakeC
	images   map[string]bool
	inspects int
	down     bool // docker does not answer
	// compose decides the outcome of a compose subcommand; nil: success.
	compose func(ctx context.Context, sub string, c dockerway.Cmd) (string, error)
	// poll, when set, answers the n-th docker inspect (1-based) instead of cs.
	poll func(n int) []fakeC
	// stickyUp mimics compose: containers that exist keep their working dir on
	// "up -d" (same image, same config) unless --force-recreate is given.
	stickyUp bool
	// ignoreRecreate: even --force-recreate leaves the containers where they were.
	ignoreRecreate bool
}

func (f *fakeDocker) Run(ctx context.Context, c dockerway.Cmd) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, c)
	f.mu.Unlock()
	switch c.Args[0] {
	case "ps":
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.down {
			return "Cannot connect to the Docker daemon", fmt.Errorf("exit status 1")
		}
		var ids []string
		for _, x := range f.cs {
			ids = append(ids, x.Name)
		}
		return strings.Join(ids, "\n"), nil
	case "inspect":
		f.mu.Lock()
		f.inspects++
		cs := f.cs
		if f.poll != nil {
			cs = f.poll(f.inspects)
		}
		f.mu.Unlock()
		var b strings.Builder
		for _, x := range cs {
			fmt.Fprintf(&b, "/%s|%s|%s|%d|%s\n", x.Name, x.State, x.Health, x.Restarts, x.WorkDir)
		}
		return b.String(), nil
	case "image":
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.images[c.Args[2]] {
			return "", nil
		}
		return "Error: No such image", fmt.Errorf("exit status 1")
	case "compose":
		sub := ""
		for i, a := range c.Args {
			if a == "-f" && i+2 < len(c.Args) {
				sub = c.Args[i+2]
				break
			}
		}
		if f.compose != nil {
			if out, err := f.compose(ctx, sub, c); err != nil {
				return out, err
			}
		}
		if strings.HasPrefix(sub, "up") {
			f.composeUp(c)
		}
		if sub == "build" {
			f.mu.Lock()
			f.images[envOf(c, "KEEPER_IMAGE")] = true
			f.mu.Unlock()
		}
		return "", nil
	}
	return "", fmt.Errorf("unexpected docker %v", c.Args)
}

// composeUp "creates" the container from c's directory, unless compose would
// keep the existing one (stickyUp without an effective --force-recreate).
func (f *fakeDocker) composeUp(c dockerway.Cmd) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.cs) > 0 && f.stickyUp && (!slices.Contains(c.Args, "--force-recreate") || f.ignoreRecreate) {
		return
	}
	f.cs = []fakeC{{Name: "web-1", State: "running", WorkDir: c.Dir}}
}

func envOf(c dockerway.Cmd, key string) string {
	v := ""
	for _, e := range c.Env {
		if k, val, ok := strings.Cut(e, "="); ok && k == key {
			v = val
		}
	}
	return v
}

// composeCalls lists the compose subcommands run so far, in order.
func (f *fakeDocker) composeCalls() []dockerway.Cmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []dockerway.Cmd
	for _, c := range f.calls {
		if c.Args[0] == "compose" {
			out = append(out, c)
		}
	}
	return out
}

func subOf(c dockerway.Cmd) string {
	for i, a := range c.Args {
		if a == "-f" {
			return strings.Join(c.Args[i+2:], " ")
		}
	}
	return ""
}

// rig is a real git repository standing in for the remote, a keeper home, the
// real Deployer and Keeper, and the fake docker.
type rig struct {
	t      *testing.T
	home   string
	remote string
	clk    *clock.Fake
	dock   *fakeDocker
	way    *dockerway.Way
	dep    *deploy.Deployer
	keeper *deploy.Keeper
	svc    *services.Service
	mu     sync.Mutex
	notes  []string
	probe  func() bool
	owner  *upOwner
	n      int
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newRig(t *testing.T, edit func(*services.Service)) *rig {
	t.Helper()
	base := t.TempDir()
	r := &rig{t: t, home: filepath.Join(base, "home"), remote: filepath.Join(base, "remote"),
		clk: clock.NewFake(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)), probe: func() bool { return true }}
	if err := os.MkdirAll(r.remote, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, r.remote, "init", "-q", "-b", "main")
	r.dock = &fakeDocker{images: map[string]bool{}}
	r.way = &dockerway.Way{Runner: r.dock, Clock: r.clk, SecretsDir: "/secrets",
		Probe: func(context.Context, string) bool { return r.probe() },
		Wait:  func(_ context.Context, d time.Duration) error { r.clk.Advance(d); return nil }}
	sup := &supervise.Supervisor{Clock: r.clk, Pause: func(time.Duration) {}}
	r.dep = &deploy.Deployer{Home: r.home, Clock: r.clk, Sup: sup, Docker: r.way,
		Fetch:  r.localFetch,
		Notify: func(s string) { r.mu.Lock(); r.notes = append(r.notes, s); r.mu.Unlock() },
		Wait:   func(context.Context, time.Duration) error { return nil }}
	r.svc = &services.Service{Name: "web", Way: "docker", Repo: "acme/web", Dir: filepath.Join(r.home, "services", "web"),
		Deploy: "auto", Health: "http://127.0.0.1:8081/health", SettleWaitS: "20s", SettleEveryS: "5s", SettleOK: 2,
		Env: map[string]string{"MODE": "prod"}}
	if edit != nil {
		edit(r.svc)
	}
	if err := r.svc.Finish(r.home); err != nil {
		t.Fatal(err)
	}
	m := map[string]*services.Service{"web": r.svc}
	r.keeper = &deploy.Keeper{Home: r.home, Clock: r.clk, Dep: r.dep, Sup: sup,
		Services: func() (map[string]*services.Service, error) { return m, nil }, Notify: r.dep.Notify}
	return r
}

// commit changes the repository (every commit differs) and returns its sha.
func (r *rig) commit() string {
	r.t.Helper()
	r.n++
	files := map[string]string{"compose.yaml": "services:\n  web:\n    image: ${KEEPER_IMAGE}\n", "app/main.txt": fmt.Sprint(r.n)}
	for name, body := range files {
		p := filepath.Join(r.remote, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
	runGit(r.t, r.remote, "add", "-A")
	runGit(r.t, r.remote, "commit", "-q", "-m", fmt.Sprint("c", r.n))
	return runGit(r.t, r.remote, "rev-parse", "HEAD")
}

// request queues a request and runs one keeper round.
func (r *rig) request(req deploy.Request) {
	r.t.Helper()
	if err := deploy.Enqueue(r.home, req); err != nil {
		r.t.Fatal(err)
	}
	if err := r.keeper.Poll(context.Background()); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) manual(sha string, takeover bool) {
	r.t.Helper()
	r.request(deploy.Request{Service: "web", SHA: sha, Manual: true, Takeover: takeover})
}

func (r *rig) notices() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.notes, "\n")
}

func (r *rig) records() []deploy.Record { return deploy.Records(r.svc) }

// localFetch stands in for `foreman source fetch`: clone from the local
// repository when the workspace is absent, else fetch.
func (r *rig) localFetch(_ context.Context, _, dir string) error {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
			return err
		}
		runGit(r.t, filepath.Dir(dir), "clone", "-q", "--no-checkout", r.remote, dir)
		return nil
	}
	runGit(r.t, dir, "fetch", "-q", "--prune", "--tags", "origin")
	return nil
}
