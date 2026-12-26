// Package deploytest is a test rig for the keeper's deploy package: a real git
// repository standing in for the remote, a keeper home and a Deployer with a
// fake clock and a fake mise. Only tests import it.
package deploytest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/ownerask"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

// Rig: services run as real processes (`sleep`); the build is a shell script
// run through the fake mise; waits return at once.
type Rig struct {
	T       *testing.T
	Base    string // holds the home, the remote, the build counter, mise.argv
	Home    string
	Remote  string
	Counter string // one line per build
	Clk     *clock.Fake
	Sup     *supervise.Supervisor
	Dep     *deploy.Deployer
	mu      sync.Mutex
	notes   []string
}

// Git runs git in dir as a fixed test identity.
func Git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// New makes a rig whose remote is an empty repository on main.
func New(t *testing.T) *Rig {
	t.Helper()
	base := t.TempDir()
	r := &Rig{T: t, Base: base, Home: filepath.Join(base, "home"), Remote: filepath.Join(base, "remote"), Counter: filepath.Join(base, "builds"),
		Clk: clock.NewFake(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))}
	if err := os.MkdirAll(r.Remote, 0o755); err != nil {
		t.Fatal(err)
	}
	Git(t, r.Remote, "init", "-q", "-b", "main")
	r.Sup = &supervise.Supervisor{Clock: r.Clk, Pause: func(time.Duration) {}}
	r.Dep = &deploy.Deployer{Home: r.Home, Clock: r.Clk, Sup: r.Sup, Fetch: r.fetch, Mise: r.fakeMise(),
		Notify: func(s string) { r.mu.Lock(); r.notes = append(r.notes, s); r.mu.Unlock() },
		Wait:   func(context.Context, time.Duration) error { return nil },
		Probes: map[string]func(context.Context) bool{}, Check: map[string]func(context.Context, string) error{}}
	return r
}

// fakeMise records its argv in Base/mise.argv and runs what follows `exec --`.
func (r *Rig) fakeMise() string {
	p := filepath.Join(r.Base, "mise")
	body := "#!/bin/sh\necho \"$@\" > '" + r.File("mise.argv") + "'\nshift 2\nexec \"$@\"\n"
	syscall.ForkLock.RLock() // no fork may inherit the write descriptor: exec would fail "text file busy"
	defer syscall.ForkLock.RUnlock()
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		r.T.Fatal(err)
	}
	return p
}

// File is the path of a scratch file in Base.
func (r *Rig) File(name string) string { return filepath.Join(r.Base, name) }

// Read is the content of a file ("" when absent).
func Read(path string) string { b, _ := os.ReadFile(path); return string(b) }

// fetch stands in for `foreman source fetch`.
func (r *Rig) fetch(_ context.Context, _, dir string) error {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
			return err
		}
		Git(r.T, filepath.Dir(dir), "clone", "-q", "--no-checkout", r.Remote, dir)
		return nil
	}
	Git(r.T, dir, "fetch", "-q", "--prune", "--tags", "origin")
	return nil
}

// Put writes a file into the remote's work tree (committed by Commit).
func (r *Rig) Put(name, body string) {
	r.T.Helper()
	if err := os.WriteFile(filepath.Join(r.Remote, name), []byte(body), 0o755); err != nil {
		r.T.Fatal(err)
	}
}

// Commit commits the app (a sleeping process) and a mise.toml unless one is
// there already; it returns the commit.
func (r *Rig) Commit(msg string) string {
	r.T.Helper()
	r.Put("app.sh", "#!/bin/sh\nexec sleep 3600\n")
	r.Put("mode", msg+"\n")
	if _, err := os.Stat(filepath.Join(r.Remote, "mise.toml")); err != nil {
		r.Put("mise.toml", "[tools]\n")
	}
	Git(r.T, r.Remote, "add", "-A")
	Git(r.T, r.Remote, "commit", "-q", "-m", msg)
	return Git(r.T, r.Remote, "rev-parse", "HEAD")
}

// Service is a host service built from the repository; edit may change it.
func (r *Rig) Service(name string, edit func(*services.Service)) *services.Service {
	r.T.Helper()
	s := &services.Service{Name: name, Way: "host", Repo: "acme/app", Dir: filepath.Join(r.Home, "services", name),
		Build:     []string{"sh", "-c", "mkdir -p bin && cp app.sh bin/app && cp mode bin/mode && chmod +x bin/app && echo b >> " + r.Counter},
		Artifacts: []string{"bin"}, Run: []string{"./bin/app"}, Deploy: "auto", SettleWaitS: "20s", SettleEveryS: "5s", SettleOK: 2}
	if edit != nil {
		edit(s)
	}
	if err := s.Finish(r.Home); err != nil {
		r.T.Fatal(err)
	}
	r.Dep.Probes[name] = func(context.Context) bool { // healthy once the release says "ok" in bin/mode
		return strings.TrimSpace(Read(filepath.Join(s.Dir, "current", "bin", "mode"))) == "ok"
	}
	r.T.Cleanup(func() { r.Sup.Stop(name, 0) })
	return s
}

// Builds is how many builds ran.
func (r *Rig) Builds() int { return strings.Count(Read(r.Counter), "b") }

// Notices is every owner notice the deployer sent.
func (r *Rig) Notices() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.notes, "\n")
}

// Deploy deploys the services at the remote's tip as a manual deploy and
// returns the only result.
func (r *Rig) Deploy(ss ...*services.Service) deploy.Result {
	r.T.Helper()
	rs := r.Dep.Deploy(context.Background(), ss, "", true)
	if len(rs) != len(ss) {
		r.T.Fatalf("results: %+v", rs)
	}
	return rs[0]
}

// owner answers nothing and reports CI green.
type owner struct{}

func (owner) Notice(context.Context, string) error                         { return nil }
func (owner) Ask(context.Context, ask.Ask) error                           { return nil }
func (owner) Answer(context.Context, string) (string, error)               { return "", nil }
func (owner) CI(context.Context, string, string, []string) (string, error) { return "green", nil }

// Keeper is a keeper over the rig and ss; what it tells the owner is in Notices.
func (r *Rig) Keeper(ss ...*services.Service) *deploy.Keeper {
	m := map[string]*services.Service{}
	for _, s := range ss {
		m[s.Name] = s
	}
	return &deploy.Keeper{Home: r.Home, Clock: r.Clk, Dep: r.Dep, Sup: r.Sup, Owner: owner{}, Notify: r.Dep.Notify,
		Out:      &ownerask.Outbox{Home: r.Home, Clock: r.Clk, Owner: owner{}},
		Services: func() (map[string]*services.Service, error) { return m, nil }}
}
