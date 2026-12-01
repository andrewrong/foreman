package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/andrewrong/foreman/internal/app/stages"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// serveHealth puts the daemon's loopback handler behind an httptest server and
// returns what GET /health answers.
func serveHealth(t *testing.T, a *App, clk clock.Clock) func() (int, server.HealthInfo) {
	t.Helper()
	srv := httptest.NewServer(server.Source{Lifecycle: a.LifecycleHooks(clk)}.ServiceHandler())
	t.Cleanup(srv.Close)
	return func() (int, server.HealthInfo) {
		t.Helper()
		resp, err := http.Get(srv.URL + server.HealthPath)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var h server.HealthInfo
		if err := json.NewDecoder(resp.Body).Decode(&h); err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, h
	}
}

func shortDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "fml") // unix socket paths are short on macOS
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

// stubAdapter builds an invocation that is never run.
type stubAdapter struct{}

func (stubAdapter) Name() string                   { return "stub" }
func (stubAdapter) Capabilities() api.Capabilities { return api.Capabilities{} }
func (stubAdapter) BuildInvocation(api.RunSpec) (api.Invocation, error) {
	return api.Invocation{Argv: []string{"true"}, Timeout: time.Minute}, nil
}
func (stubAdapter) ParseStream(io.Reader) iter.Seq[api.Event] { return func(func(api.Event) bool) {} }

// launchStage is the real session stage over the pass-through launcher, whose
// launcher executable is exe ("": this test binary, which serves sessions).
func launchStage(t *testing.T, exe string, onLaunch func(error), adapterErr error) (stages.Session, sched.SessionJob) {
	t.Helper()
	stage := stages.Session{
		Launcher: launch.Launcher{PassThrough: true}, Exe: exe, OnLaunch: onLaunch,
		Policy: policy.Inputs{DenyWrite: []string{shortDir(t)}, Path: "/usr/bin",
			SessionGit: policy.SessionGit{Name: "s", Email: "s@users.noreply.example", DefaultBranch: "main"}},
		NewAdapter: func(api.Role, *gate.Lease) (api.Adapter, error) { return stubAdapter{}, adapterErr },
		Finish:     stages.CodeFinish,
	}
	job := sched.SessionJob{RunID: "r1", StepID: "S1", Role: sched.RoleCoder, RunDir: shortDir(t), SessionRepo: shortDir(t)}
	t.Cleanup(func() {
		if d, err := launch.ShortTmpPath(job.RunID, job.RunDir); err == nil {
			os.RemoveAll(d)
		}
	})
	return stage, job
}

// test:foreman-health-follows-launches (D-140): the daemon's /health turns
// 503 when a session cannot be launched (the 16:29 incident: every launch
// failed with fork/exec and nothing noticed) and back to 200 once one has
// succeeded, or once the failure is older than the window. Preparation
// failures that never reach the process start do not count.
func TestForemanHealthFollowsLaunches(t *testing.T) {
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	a := &App{}
	health := serveHealth(t, a, clk)
	life := a.lifecycleOf(clk)
	onLaunch := life.Launched
	ctx := context.Background()
	ok := func(when string) {
		t.Helper()
		if code, h := health(); code != http.StatusOK || !h.OK {
			t.Fatalf("%s: /health %d %+v, want 200", when, code, h)
		}
	}
	ok("fresh daemon")

	broken, job := launchStage(t, "/nonexistent/foreman", onLaunch, nil)
	if _, err := broken.Start(ctx, job, func() error { return nil }); err == nil {
		t.Fatal("a launch through a missing executable succeeded")
	}
	if code, h := health(); code != http.StatusServiceUnavailable || h.OK || !strings.Contains(h.Reason, "session launch failed") ||
		!strings.Contains(h.Reason, "no such file") {
		t.Fatalf("after a failed launch: /health %d %+v", code, h)
	}

	clk.Advance(server.LaunchFailWindow - time.Minute)
	life.Ticked() // the loop keeps ticking; only the launches are in question
	if code, _ := health(); code != http.StatusServiceUnavailable {
		t.Fatalf("a failure inside the window: /health %d", code)
	}

	good, job2 := launchStage(t, "", onLaunch, nil)
	if _, err := good.Start(ctx, job2, func() error { return nil }); err != nil {
		t.Fatalf("a launch through this binary: %v", err)
	}
	ok("after a successful launch")

	// The next failure turns it unhealthy again and ages out by itself.
	broken, job3 := launchStage(t, "/nonexistent/foreman", onLaunch, nil)
	_, _ = broken.Start(ctx, job3, func() error { return nil })
	if code, _ := health(); code != http.StatusServiceUnavailable {
		t.Fatalf("second failure: /health %d", code)
	}
	clk.Advance(server.LaunchFailWindow)
	life.Ticked()
	ok("failure older than the window")

	// A Run that cannot even be prepared never reached the process start.
	bad, job4 := launchStage(t, "", onLaunch, errors.New("no adapter"))
	if _, err := bad.Start(ctx, job4, func() error { return nil }); err == nil {
		t.Fatal("start with a broken adapter succeeded")
	}
	ok("preparation failure")
}

// test:foreman-health-needs-recent-tick (D-140): /health is 503 once the
// scheduler loop has not ticked for server.TickStale, whatever else is true, and a
// drain, which is a state and not a fault, never makes it unhealthy.
func TestForemanHealthNeedsRecentTick(t *testing.T) {
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	a := &App{}
	health := serveHealth(t, a, clk)
	hooks := a.LifecycleHooks(clk)
	hooks.Drain(time.Hour)
	clk.Advance(server.TickStale - time.Second)
	if code, _ := health(); code != http.StatusOK {
		t.Fatalf("a drained daemon with a fresh loop: /health %d", code)
	}
	clk.Advance(2 * time.Second)
	if code, h := health(); code != http.StatusServiceUnavailable || !strings.Contains(h.Reason, "has not ticked") {
		t.Fatalf("a loop that stopped: /health %d %+v", code, h)
	}
	a.lifecycleOf(clk).Ticked()
	if code, _ := health(); code != http.StatusOK {
		t.Fatalf("after a tick: /health %d", code)
	}
}

// test:scheduler-starts-nothing-while-draining (D-140): while keeper has the
// daemon drained no new session starts, running ones are waited for and
// listed, and resuming lets work start again.
func TestSchedulerStartsNothingWhileDraining(t *testing.T) {
	r := newHealthRig(t)
	hooks := r.app.LifecycleHooks(r.clk)
	r.submit("R-a-1")
	hooks.Drain(2 * time.Hour)
	r.tick()
	r.tick()
	if r.a.starts != 0 || r.stepState("R-a-1/S1") != "queued" {
		t.Fatalf("a session started while draining: %d starts, step %s", r.a.starts, r.stepState("R-a-1/S1"))
	}
	if st := hooks.State(); !st.Draining || !st.Ready {
		t.Fatalf("a drained daemon with nothing running: %+v (a pending Run is not waited for)", st)
	}

	run := func(status string) {
		t.Helper()
		err := r.stores.Work.Write(context.Background(), func(tx *sql.Tx) error {
			_, err := tx.Exec(`INSERT OR REPLACE INTO runs (id, req_id, role, status, spec_version, dir, config_rev, started_at, pid, pid_start)
				VALUES ('r9', 'R-a-1', 'coder', ?, 1, 'd', 1, '2026-01-01T00:00:00.000000000Z', 4242, 'x')`, status)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	run("running")
	if st := hooks.State(); st.Ready || len(st.WaitingOn) != 1 || !strings.Contains(st.WaitingOn[0], "r9") {
		t.Fatalf("a running Run must be waited for and named: %+v", st)
	}
	run("ended")
	if st := hooks.State(); !st.Ready {
		t.Fatalf("not ready after the Run ended: %+v", st)
	}

	hooks.Resume()
	if st := hooks.State(); st.Draining {
		t.Fatalf("still draining after resume: %+v", st)
	}
	r.tick()
	if r.a.starts != 1 {
		t.Fatalf("resume did not let work start: %d starts", r.a.starts)
	}
}

// test:foreman-drain-expires (D-140): a drain lifts itself after its ttl, so a
// keeper that died cannot stop dispatch for good.
func TestForemanDrainExpires(t *testing.T) {
	r := newHealthRig(t)
	hooks := r.app.LifecycleHooks(r.clk)
	r.submit("R-a-1")
	hooks.Drain(time.Hour)
	r.tick()
	if r.a.starts != 0 {
		t.Fatal("a session started while draining")
	}
	r.clk.Advance(time.Hour)
	if hooks.State().Draining {
		t.Fatal("still draining at the ttl")
	}
	r.tick()
	if r.a.starts != 1 {
		t.Fatalf("an expired drain still holds dispatch: %d starts", r.a.starts)
	}
}
