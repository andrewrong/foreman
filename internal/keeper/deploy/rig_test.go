package deploy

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
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// rig is a real git repository standing in for the remote, a keeper home, and
// a Deployer whose clock is fake and whose waits return at once. Services run
// as real processes (`sleep`), so settle, stop and rollback act on them.
type rig struct {
	t       *testing.T
	home    string
	remote  string
	counter string // one line per build
	clk     *clock.Fake
	sup     *supervise.Supervisor
	dep     *Deployer
	mu      sync.Mutex
	notes   []string
	waits   int
	n       int // makes every commit differ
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

func newRig(t *testing.T) *rig {
	t.Helper()
	base := t.TempDir()
	r := &rig{t: t, home: filepath.Join(base, "home"), remote: filepath.Join(base, "remote"), counter: filepath.Join(base, "builds"),
		clk: clock.NewFake(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))}
	if err := os.MkdirAll(r.remote, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, r.remote, "init", "-q", "-b", "main")
	r.sup = &supervise.Supervisor{Clock: r.clk, Pause: func(time.Duration) {}}
	r.dep = &Deployer{Home: r.home, Clock: r.clk, Sup: r.sup,
		Fetch:  r.localFetch,
		Notify: func(s string) { r.mu.Lock(); r.notes = append(r.notes, s); r.mu.Unlock() },
		Wait:   func(context.Context, time.Duration) error { r.mu.Lock(); r.waits++; r.mu.Unlock(); return nil },
		Probes: map[string]func(context.Context) bool{}, Check: map[string]func(context.Context, string) error{}}
	r.dep.Mise = r.fakeMise(base)
	return r
}

// fakeMise is a mise that records its argv in base (mise.argv)
// and runs the command after `exec --`.
func (r *rig) fakeMise(base string) string {
	p := filepath.Join(base, "mise")
	body := "#!/bin/sh\necho \"$@\" > '" + base + "/mise.argv'\nshift 2\nexec \"$@\"\n"
	syscall.ForkLock.RLock() // no fork may inherit the write descriptor: exec would fail "text file busy"
	defer syscall.ForkLock.RUnlock()
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		r.t.Fatal(err)
	}
	return p
}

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

// commit writes the app (a sleeping process) and its mode file and commits.
func (r *rig) commit(mode string, extra ...string) string {
	r.t.Helper()
	files := map[string]string{"app.sh": "#!/bin/sh\nexec sleep 3600\n", "mode": mode + "\n"}
	if mode == "crash" {
		files["app.sh"] = "#!/bin/sh\nexit 3\n"
	}
	for _, e := range extra {
		files[e] = mode
	}
	if _, err := os.Stat(filepath.Join(r.remote, "mise.toml")); err != nil {
		files["mise.toml"] = "[tools]\n" // a host build needs one (D-417)
	}
	for name, body := range files {
		p := filepath.Join(r.remote, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			r.t.Fatal(err)
		}
	}
	runGit(r.t, r.remote, "add", "-A")
	runGit(r.t, r.remote, "commit", "-q", "-m", "mode "+mode)
	return runGit(r.t, r.remote, "rev-parse", "HEAD")
}

func (r *rig) service(name string, edit func(*services.Service)) *services.Service {
	r.t.Helper()
	s := &services.Service{Name: name, Way: "host", Repo: "acme/app", Dir: filepath.Join(r.home, "services", name),
		Build:     []string{"sh", "-c", "mkdir -p bin && cp app.sh bin/app && cp mode bin/mode && chmod +x bin/app && echo b >> " + r.counter},
		Artifacts: []string{"bin"}, Run: []string{"./bin/app"}, Deploy: "auto", SettleWaitS: "20s", SettleEveryS: "5s", SettleOK: 2}
	if edit != nil {
		edit(s)
	}
	if err := s.Finish(r.home); err != nil {
		r.t.Fatal(err)
	}
	// Health: the release says "ok" in bin/mode.
	r.dep.Probes[name] = func(context.Context) bool {
		b, _ := os.ReadFile(filepath.Join(s.Dir, "current", "bin", "mode"))
		return strings.TrimSpace(string(b)) == "ok"
	}
	r.t.Cleanup(func() { r.sup.Stop(name, 0) })
	return s
}

func (r *rig) builds() int {
	b, _ := os.ReadFile(r.counter)
	return strings.Count(string(b), "b")
}

func (r *rig) notices() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.notes, "\n")
}

func one(t *testing.T, rs []Result) Result {
	t.Helper()
	if len(rs) != 1 {
		t.Fatalf("results: %+v", rs)
	}
	return rs[0]
}
