package app

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/nodemods"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// remoteRig is a remote whose main holds one commit, and its mirror.
type remoteRig struct {
	g            *wsgit.Runner
	m            *session.Mirror
	root, remote string
	clk          *clock.Fake
	// push commits to the remote's main and returns the new head.
	push func(msg string) string
}

func newRemoteRig(t *testing.T, files map[string]string) remoteRig {
	t.Helper()
	ctx, root := context.Background(), t.TempDir()
	clk := clock.NewFake(time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC))
	g, err := wsgit.New(wsgit.Config{Home: filepath.Join(root, "home"), Clock: clk,
		Ident: &wsgit.Identity{Name: "seed", Email: "seed@users.noreply.example"}})
	if err != nil {
		t.Fatal(err)
	}
	run := func(dir string, args ...string) {
		t.Helper()
		if _, err := g.Run(ctx, dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	remote, work := filepath.Join(root, "remote.git"), filepath.Join(root, "work")
	run("", "init", "--bare", "-b", "main", remote)
	run("", "init", "-b", "main", work)
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(work, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		run(work, "add", name)
	}
	push := func(msg string) string {
		t.Helper()
		run(work, "commit", "--allow-empty", "-m", msg)
		run(work, "push", remote, "HEAD:refs/heads/main")
		sha, _ := g.Line(ctx, work, "rev-parse", "HEAD")
		return sha
	}
	push("seed")
	m, err := session.CloneMirror(ctx, g, filepath.Join(root, "mirror.git"), remote)
	if err != nil {
		t.Fatal(err)
	}
	m.UseClock(clk)
	return remoteRig{g: g, m: m, root: root, remote: remote, clk: clk, push: push}
}

// warmRig is one project whose mirror holds files, wired for the real warm-up.
func warmRig(t *testing.T, files map[string]string) (*App, *Project, Config, *clock.Fake) {
	t.Helper()
	r := newRemoteRig(t, files)
	initDir := func(name string) *integrate.Dir {
		t.Helper()
		d, err := integrate.Init(context.Background(), r.g, r.m, filepath.Join(r.root, name),
			wsgit.Identity{Name: "seed", Email: "seed@users.noreply.example"})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	p := &Project{ProjectID: "demo", Mirror: r.m, Integ: initDir("integrate"), WarmSrc: initDir("warm-integrate"), CacheDir: t.TempDir()}
	a := &App{Project: p, Projects: []*Project{p}}
	return a, p, Config{Clock: r.clk, Path: "/usr/bin:/bin", Environ: func() []string { return nil }}, r.clk
}

// D-687 (a): a cache warmed from the warm-up's own directory serves a build of
// the check stage's checkout (exported from the integration directory, at
// another path) without compiling anything; the directory holds no objects.
func TestCacheWarmedFromOwnDirStillHits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go not on PATH")
	}
	_, p, cfg, _ := warmRig(t, map[string]string{"go.mod": "module example.test/hit\n\ngo 1.21\n",
		"hit.go": "package hit\n\nfunc Hit(a int) int { return a + 1 }\n"})
	cfg.Path = filepath.Dir(goBin) + ":/usr/bin:/bin"
	if c, ran := p.warmIfAdvanced(ctx, cfg); !ran || !c.OK {
		t.Fatalf("warm = %+v ran=%v", c, ran)
	}
	sha, _, err := p.readyHead(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "check", "co")
	if err := p.Integ.SyncFromMirror(ctx); err != nil {
		t.Fatal(err)
	}
	if err := p.Integ.ExportCheckout(ctx, sha, other); err != nil {
		t.Fatal(err)
	}
	live, err := launch.LiveVersion(p.CacheDir)
	if err != nil {
		t.Fatal(err)
	}
	build := func(gocache string) string {
		t.Helper()
		cmd := exec.Command(goBin, "build", "-x", "./...")
		cmd.Dir = other
		cmd.Env = []string{"PATH=" + cfg.Path, "HOME=" + t.TempDir(), "GOFLAGS=" + policy.DefaultGoFlags,
			"GOTOOLCHAIN=local", "GOCACHE=" + gocache, "GOMODCACHE=" + filepath.Join(p.CacheDir, live, "gomod")}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go build: %v\n%s", err, out)
		}
		return string(out)
	}
	if out := build(filepath.Join(p.CacheDir, live, "gocache")); strings.Contains(out, "/compile ") {
		t.Errorf("the build of the check checkout compiled again:\n%s", out)
	}
	if out := build(t.TempDir()); !strings.Contains(out, "/compile ") { // the control: a miss shows
		t.Fatalf("a build over an empty cache shows no compile step:\n%s", out)
	}
	var size int64
	_ = filepath.WalkDir(p.WarmSrc.Path, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, e := d.Info(); e == nil {
				size += fi.Size()
			}
		}
		return nil
	})
	t.Logf("warm directory: %d bytes", size)
	if size > 100<<10 {
		t.Errorf("the warm directory holds %d bytes, want only refs and settings", size)
	}
}

// D-687 (b): a warm-up refused because another one holds the cache is not a
// failed head: the next look warms it.
func TestWarmBusyHeadStaysEligible(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, p, cfg, _ := warmRig(t, nil)
	lock, err := os.OpenFile(filepath.Join(p.CacheDir, ".warm.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if c, ran := p.warmIfAdvanced(ctx, cfg); !ran || c.OK {
		t.Fatalf("warm against a held lock = %+v ran=%v, want a refusal", c, ran)
	}
	if _, ready, err := p.readyHead(ctx); err != nil || ready {
		t.Fatalf("a refused warm-up settled the head: ready=%v err=%v", ready, err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	c, ran := p.warmIfAdvanced(ctx, cfg)
	head, _, _ := p.readyHead(ctx)
	if !ran || !c.OK || !launch.WarmCurrent(p.CacheDir, head) {
		t.Fatalf("warm after the lock was freed = %+v ran=%v, want the head warmed", c, ran)
	}
}

// D-687: while a warm-up of a project runs, nothing else waits for it: the trim
// skips the project and comes back (it would delete the node-modules units the
// warm-up has built and not yet recorded), another look returns at once, and a
// rehearsal is refused instead of warming from the same directory.
func TestRunningWarmIsNeitherTrimmedNorWaitedFor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, p, cfg, clk := warmRig(t, nil)
	ver := filepath.Join(p.CacheDir, "v-1")
	unit := filepath.Join(ver, nodemods.StoreDir, "new-unit")
	if err := os.MkdirAll(ver, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("v-1", filepath.Join(p.CacheDir, "warm")); err != nil {
		t.Fatal(err)
	}
	if err := nodemods.SaveRecord(ver, nodemods.Record{}); err != nil {
		t.Fatal(err)
	}
	built, release := make(chan struct{}), make(chan struct{})
	calls := 0
	p.warmFn = func(context.Context, Config, string) (recover.Check, error) {
		if calls++; calls > 1 {
			return recover.Check{Name: warmCheck, OK: true}, nil
		}
		if err := os.MkdirAll(unit, 0o700); err != nil {
			t.Error(err)
		}
		close(built)
		<-release
		return recover.Check{Name: warmCheck, OK: true}, nil
	}
	warmed := make(chan struct{})
	go func() { defer close(warmed); p.warmIfAdvanced(ctx, cfg) }()
	<-built
	a.startCacheTrim(ctx, cfg, nil)
	a.WaitBackground()
	if _, err := os.Stat(unit); err != nil {
		t.Errorf("the trim removed a unit of the warm in progress: %v", err)
	}
	if _, ran := p.warmIfAdvanced(ctx, cfg); ran {
		t.Error("a second look started a warm-up beside the running one")
	}
	if err := p.warmForRehearsal(ctx, cfg); err == nil {
		t.Error("a rehearsal was let in beside the running warm-up")
	}
	if calls != 1 {
		t.Errorf("%d warm-ups entered the directory, want 1", calls)
	}
	if len(a.CacheLines()) != 0 {
		t.Errorf("cache lines = %q before any trim", a.CacheLines())
	}
	close(release)
	<-warmed
	clk.Advance(cacheTrimRetry) // the skipped trim comes back
	a.startCacheTrim(ctx, cfg, nil)
	a.WaitBackground()
	if _, err := os.Stat(unit); !os.IsNotExist(err) {
		t.Fatalf("the unit the record does not name is still there after the warm: %v", err)
	}
}

// D-687, D-241: the daily trim waits for the startup warm-up, which would
// otherwise find the cache taken, skip it and let the rounds start on a cold one.
func TestCacheTrimWaitsForStartupWarm(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, p, cfg, _ := warmRig(t, nil)
	if c, ran := p.warmIfAdvanced(ctx, cfg); !ran || !c.OK {
		t.Fatalf("warm = %+v ran=%v", c, ran)
	}
	p.cache.last.Store(nil)
	a.bgWarm.running = true // the startup warm-up has not reached the project yet
	a.startCacheTrim(ctx, cfg, nil)
	a.WaitBackground()
	if got := a.CacheLines(); len(got) != 0 {
		t.Fatalf("trimmed during the startup warm-up: %q", got)
	}
	a.bgWarm.running = false
	a.startCacheTrim(ctx, cfg, nil)
	a.WaitBackground()
	if len(a.CacheLines()) != 1 {
		t.Fatal("the trim did not run once the startup warm-up was over")
	}
}

// D-687 (e): closing the daemon ends a warm-up that is not the loop's own (the
// onboarding rehearsal's) and waits for it; the head is not marked failed.
func TestCloseCancelsAndAwaitsRehearsalWarm(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, p, cfg, _ := warmRig(t, nil)
	a.ownWarms()
	entered := make(chan struct{})
	var over bool
	p.warmFn = func(ctx context.Context, _ Config, _ string) (recover.Check, error) {
		close(entered)
		<-ctx.Done()
		over = true
		return recover.Check{Name: warmCheck, Detail: "cancelled"}, ctx.Err()
	}
	done := make(chan error, 1)
	go func() { done <- p.warmForRehearsal(ctx, cfg) }()
	<-entered
	a.stopWarm()
	if !over {
		t.Fatal("stopWarm returned before the warm-up ended")
	}
	if <-done == nil {
		t.Error("a cancelled warm-up reported success to the rehearsal")
	}
	if _, ready, _ := p.readyHead(ctx); ready {
		t.Error("a cancelled warm-up settled the head")
	}
}
