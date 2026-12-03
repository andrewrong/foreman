package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

// putRun writes (or replaces) a Run row of the rig's requirement R-a-1.
func (r *healthRig) putRun(id, role, status, dir string, pid int, start string) {
	r.t.Helper()
	var p, s any
	if pid > 0 {
		p, s = pid, start
	}
	err := r.stores.Work.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT OR REPLACE INTO runs (id, req_id, role, status, spec_version, dir, config_rev, started_at, pid, pid_start)
			VALUES (?, 'R-a-1', ?, ?, 1, ?, 1, '2026-01-01T00:00:00.000000000Z', ?, ?)`, id, role, status, dir, p, s)
		return err
	})
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *healthRig) runStatus(id string) (st string) {
	r.t.Helper()
	err := r.stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT status FROM runs WHERE id = ?`, id).Scan(&st)
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return st
}

// drainedRig is a rig with requirement R-a-1 loaded and keeper's drain in force.
func drainedRig(t *testing.T) (*healthRig, *server.LifecycleHooks) {
	t.Helper()
	r := newHealthRig(t)
	hooks := r.app.LifecycleHooks(r.clk)
	r.submit("R-a-1")
	hooks.Drain(time.Hour)
	r.tick()
	r.tick()
	return r, hooks
}

// liveSession starts a real detached process and records it in dir/pid.json
// the way the launcher does. The process is reaped when the test ends.
func liveSession(t *testing.T, dir string) (pid int, start string, gone <-chan struct{}) {
	t.Helper()
	cmd := exec.Command("sleep", "600")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); <-done })
	start, _, ok := launch.ProcInfo(cmd.Process.Pid)
	if !ok {
		t.Fatal("cannot read the start time of the session process")
	}
	raw, _ := json.Marshal(launch.PidFile{Pid: cmd.Process.Pid, StartTime: start})
	if err := os.WriteFile(filepath.Join(dir, launch.PidFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid, start, done
}

// test:drain-ignores-run-without-process (D-255): a Run whose row says running
// but whose process is gone does not hold the drain: the daemon is ready at
// once. Its row is left for the crash path of the session driver.
func TestDrainIgnoresRunWithoutProcess(t *testing.T) {
	r, hooks := drainedRig(t)
	r.putRun("r9", "coder", "running", t.TempDir(), 4242, "never-started")
	st := hooks.State()
	if !st.Draining || !st.Ready || len(st.WaitingOn) != 0 {
		t.Fatalf("a Run whose process is gone held the drain: %+v", st)
	}
}

// test:drain-reverts-stuck-inprocess-run (D-255): a check/ci_watch/merge Run
// has no pid. It is waited for during the grace (its goroutine may still be
// finishing); once the grace has passed the drain stops waiting and the row
// goes back to pending, which is what a halted legacy step does, so the
// owning step starts it afresh after resume.
func TestDrainRevertsStuckInprocessRun(t *testing.T) {
	r, hooks := drainedRig(t)
	r.putRun("c1", "check", "running", t.TempDir(), 0, "")
	if st := hooks.State(); st.Ready || len(st.WaitingOn) != 1 {
		t.Fatalf("an in-process Run must be waited for within the grace: %+v", st)
	}
	r.clk.Advance(DrainGrace)
	st := hooks.State()
	if !st.Ready || len(st.WaitingOn) != 0 {
		t.Fatalf("still waiting for an in-process Run after the grace: %+v", st)
	}
	if got := r.runStatus("c1"); got != "pending" {
		t.Fatalf("stuck check Run is %q, want pending so it can be started again", got)
	}
}

// test:drain-stops-live-session-after-grace (D-255): a session that is really
// alive is waited for and named for the grace period; after it the process is
// killed (its row is left for the crash path, which also keeps the harness
// session for session_resume) and the drain is ready, so the switch happens.
func TestDrainStopsLiveSessionAfterGrace(t *testing.T) {
	r, hooks := drainedRig(t)
	dir := t.TempDir()
	pid, start, gone := liveSession(t, dir)
	r.putRun("r7", "coder", "running", dir, pid, start)
	if st := hooks.State(); st.Ready || len(st.WaitingOn) != 1 {
		t.Fatalf("a live session must be waited for within the grace: %+v", st)
	}
	r.clk.Advance(DrainGrace - 1)
	if st := hooks.State(); st.Ready {
		t.Fatalf("grace not over yet but ready: %+v", st)
	}
	r.clk.Advance(1)
	if st := hooks.State(); !st.Ready {
		t.Fatalf("not ready after the grace: %+v", st)
	}
	<-gone // the session process really exited
	if got := r.runStatus("r7"); got != "running" {
		t.Fatalf("the killed Run's row must stay for the crash path, got %q", got)
	}
}

// test:drain-grace-restarts-with-drain (D-255): the grace counts from the
// start of the drain in force; a repeated drain request does not extend it,
// a resumed and re-drained daemon gets a fresh one.
func TestDrainGraceRestartsWithDrain(t *testing.T) {
	r, hooks := drainedRig(t)
	r.putRun("c1", "check", "running", t.TempDir(), 0, "")
	r.clk.Advance(DrainGrace - 1)
	hooks.Drain(time.Hour) // keeper asks again: the grace does not restart
	r.clk.Advance(1)
	if st := hooks.State(); !st.Ready {
		t.Fatalf("a repeated drain restarted the grace: %+v", st)
	}
	hooks.Resume()
	r.putRun("c2", "check", "running", t.TempDir(), 0, "")
	hooks.Drain(time.Hour)
	if st := hooks.State(); st.Ready {
		t.Fatalf("a new drain did not get a fresh grace: %+v", st)
	}
}
