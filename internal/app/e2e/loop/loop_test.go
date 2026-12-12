package loop

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

// serving is a running Serve. The loop reports every tick and heartbeat on a
// channel, so a test advances the fake clock and then waits for exactly the
// event it caused: nothing sleeps.
type serving struct {
	t      *testing.T
	clk    *clock.Fake
	cancel context.CancelFunc
	done   chan error
	ticks  chan bool
	beats  chan struct{}
	out    *SyncBuf
}

// step moves the clock by d and waits for the tick that causes.
func (sv *serving) step(d time.Duration) bool {
	sv.t.Helper()
	sv.clk.Advance(d)
	return <-sv.ticks
}

func (sv *serving) stop() {
	sv.t.Helper()
	sv.cancel()
	if err := <-sv.done; err != nil {
		sv.t.Fatalf("Serve = %v, want nil on shutdown", err)
	}
}

func serve(t *testing.T, a *app.App, cfg app.Config, clk *clock.Fake, tick time.Duration, afterTick func()) *serving {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	sv := &serving{t: t, clk: clk, cancel: cancel, done: make(chan error, 1),
		ticks: make(chan bool, 1000), beats: make(chan struct{}, 1000), out: &SyncBuf{}}
	t.Cleanup(cancel)
	go func() {
		sv.done <- a.Serve(ctx, cfg, app.LoopOptions{Tick: tick, Out: sv.out,
			OnTick: func(progressed bool, err error) {
				if err != nil {
					t.Errorf("tick error: %v", err)
				}
				a.WaitBackground() // the test moves the clock only once the tick's background checks are over
				if afterTick != nil {
					afterTick()
				}
				sv.ticks <- progressed
			},
			OnBeat: func() { sv.beats <- struct{}{} }})
	}()
	return sv
}

// The resident loop carries a requirement to done on a fake clock and the
// scripted harness, writes one log line per tick that did something and none
// for idle ticks, and re-warms the project cache when the stages moved the
// mirror's default branch head (D-088): the cache ends at the new head.
func TestServeRunsRequirementToDoneAndRewarms(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	warmedBefore := launch.WarmedCommit(s.App.CacheDir)
	s.F.PushMain(map[string]string{"OTHER.txt": "moves main\n"}, "main moves")
	head := s.F.RemoteSHA("refs/heads/main")
	if warmedBefore == head {
		t.Fatal("fixture: the cache was already warmed at the new head")
	}

	sv := serve(t, s.App, s.Cfg, s.Clk, app.DefaultTick, s.App.Sched.WaitSessions) // D-119: CI is polled once a minute
	progressedTicks := 0
	if <-sv.ticks { // the first tick runs at once
		progressedTicks++
	}
	for i := 0; i < 200 && !s.AllDone(); i++ {
		if sv.step(app.DefaultTick) {
			progressedTicks++
		}
	}
	if !s.AllDone() {
		t.Fatalf("requirement not done after 200 ticks; rows %v\n%s", s.Rows, sv.out.String())
	}
	// D-179: the merged requirement's session repository is deleted by the
	// reconciler pass after the merge; that pass is a progress tick and is
	// counted. Once it is released the daemon is idle again.
	var repoState, repoDir string
	for i := 0; i < 10 && repoState != "released"; i++ {
		Query(t, s.App, `SELECT session_repo_state, COALESCE(session_repo, '') FROM requirements WHERE id = '`+ReqID+`'`, &repoState, &repoDir)
		if repoState != "released" && sv.step(app.DefaultTick) {
			progressedTicks++
		}
	}
	Query(t, s.App, `SELECT session_repo_state, COALESCE(session_repo, '') FROM requirements WHERE id = '`+ReqID+`'`, &repoState, &repoDir)
	if repoState != "released" {
		t.Fatalf("session_repo_state = %q after the requirement was done, want released\n%s", repoState, sv.out.String())
	}
	if _, err := os.Stat(filepath.Join(s.F.Home, "projects", "p", "sessions", ReqID)); !os.IsNotExist(err) {
		t.Errorf("session repository still on disk after release: %v", err)
	}
	before := sv.out.String()
	for i := 0; i < 3; i++ {
		if sv.step(app.DefaultTick) {
			t.Fatal("an idle daemon reported progress")
		}
	}
	if after := sv.out.String(); after != before {
		t.Errorf("idle ticks wrote log lines: %q", strings.TrimPrefix(after, before))
	}
	sv.stop()

	log := sv.out.String()
	if n := strings.Count(log, "tick: progressed"); n != progressedTicks || n == 0 {
		t.Errorf("%d progress lines for %d ticks that progressed\n%s", n, progressedTicks, log)
	}
	if !strings.Contains(log, "cache-warm") {
		t.Errorf("no re-warm line in the log\n%s", log)
	}
	if got := launch.WarmedCommit(s.App.CacheDir); got != head {
		t.Errorf("cache warmed at %q after the loop, want the default branch head %q", got, head)
	}
}

// The heartbeat is written when the loop starts and then once per minute of
// the injected clock, and an idle loop writes nothing else to the log.
func TestServeHeartbeatEveryMinute(t *testing.T) {
	t.Parallel()
	s := NewScenarioSeeded(t, noSeed)
	start := s.Clk.Now()
	sv := serve(t, s.App, s.Cfg, s.Clk, time.Hour, nil)
	<-sv.ticks
	check := func(want time.Time) {
		t.Helper()
		got, err := app.ReadHeartbeat(s.Cfg.Home)
		if err != nil || !got.Equal(want) {
			t.Fatalf("heartbeat = %v (%v), want %v", got, err, want)
		}
	}
	check(start)
	sv.clk.Advance(app.HeartbeatEvery - time.Second)
	if len(sv.beats) != 0 {
		t.Fatal("heartbeat written before the minute was up")
	}
	sv.clk.Advance(time.Second)
	<-sv.beats
	check(start.Add(app.HeartbeatEvery))
	sv.clk.Advance(app.HeartbeatEvery)
	<-sv.beats
	check(start.Add(2 * app.HeartbeatEvery))
	// The one health check of the project's first head reports once (the fixture's
	// repository has no Go package, so it fails; WaitBackground makes it land
	// before this look) and the day's first cache trim reports once (D-385);
	// the idle loop writes nothing else.
	got := strings.TrimPrefix(sv.out.String(), "cache trim: p before=0 after=0 files=0 dirs=0\n")
	if got != "" && !strings.HasPrefix(got, "health p: ") {
		t.Errorf("an idle loop wrote %q", got)
	}
	sv.stop()
}

// Shutdown stops dispatching and leaves a running session alone: the session
// is still alive after Serve returned, the Run is still running, and a new
// daemon on the same home takes it over and finishes the requirement with no
// second Run (restart recovery, RT-5).
func TestServeShutdownLeavesSessionsDetached(t *testing.T) {
	t.Parallel()
	e := newCrashEnv(t, true)
	app1, _ := e.open()
	Seed(t, app1, e.clk)
	// The daemon is shut down while the coder runs.
	runID, _, pid := e.coderStarted(app1)
	cfg := e.f.Config(e.clk, e.ghURL, nil)
	e.clk.Advance(time.Second)
	sv := serve(t, app1, cfg, e.clk, time.Second, nil)
	<-sv.ticks
	if _, _, status, p := e.runRow(app1, "coder"); status != "running" || p != pid {
		t.Fatalf("coder run %s: %s pid %d after the serve tick, want the running session %d", runID, status, p, pid)
	}
	sv.stop()
	if !strings.Contains(sv.out.String(), "shutdown") {
		t.Errorf("no shutdown line in the log: %q", sv.out.String())
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("session %d did not survive the shutdown: %v", pid, err)
	}
	if _, _, st, _ := e.runRow(app1, "coder"); st != "running" {
		t.Errorf("run status after shutdown: %s, want running", st)
	}
	e.crash(app1)

	app2, led2 := e.open()
	e.release()
	app1.Sched.WaitSessions()
	e.drive(app2, e.allDone(app2))
	e.assertOnce(app2, led2, 1)
}

func noSeed(*testing.T, *app.App, clock.Clock) {}

// A head that failed to warm is not tried again until the head moves, so a
// broken toolchain does not recompile on every tick.
func TestRewarmDoesNotRetryAFailedHead(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	bad := s.Cfg
	bad.Path = "/nonexistent" // no go: every warm-up fails
	ctx := context.Background()
	advance := func(name string) {
		t.Helper()
		s.F.PushMain(map[string]string{name: "x\n"}, name)
		if err := s.App.Mirror.Update(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if c, ran := s.App.Rewarm(ctx, bad); ran || !c.OK {
		t.Fatalf("up-to-date cache: ran=%v check=%v, want a quiet no-op", ran, c)
	}
	advance("a.txt")
	if c, ran := s.App.Rewarm(ctx, bad); !ran || c.OK {
		t.Fatalf("first attempt: ran=%v check=%v, want a failed warm-up", ran, c)
	}
	if _, ran := s.App.Rewarm(ctx, bad); ran {
		t.Error("the same failing head was warmed again")
	}
	advance("b.txt")
	if _, ran := s.App.Rewarm(ctx, bad); !ran {
		t.Error("a new head was not tried")
	}
	if _, ran := s.App.Rewarm(ctx, s.Cfg); ran {
		t.Error("the failed head was retried although the toolchain came back")
	}
	advance("c.txt")
	if c, ran := s.App.Rewarm(ctx, s.Cfg); !ran || !c.OK {
		t.Errorf("working toolchain after the failures: ran=%v check=%v", ran, c)
	}
}
