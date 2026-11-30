package sched

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
)

// launchStage takes the launch lock like the real stage does; the pids it
// reports exist only for run directories it launched.
type launchStage struct {
	countingStage
	launched map[string]bool
}

func (l *launchStage) Start(_ context.Context, job SessionJob, lock func() error) (Proc, error) {
	l.starts++
	if err := lock(); err != nil {
		return nil, err
	}
	l.launched[job.RunDir] = true
	return nil, nil
}

type launchedPids struct {
	noPids
	stage *launchStage
}

func (p launchedPids) ReadPid(dir string) (recover.PidFile, bool, error) {
	if p.stage.launched[dir] {
		return recover.PidFile{Pid: 4242, StartTime: "t0"}, true, nil
	}
	return recover.PidFile{}, false, nil
}
func (launchedPids) Alive(recover.PidFile) bool { return true }

func runOf(t *testing.T, s *Scheduler, stepID string) (id, status string, pid int) {
	t.Helper()
	err := s.d.DB.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT id, status, COALESCE(pid, 0) FROM runs WHERE step_id = ? ORDER BY started_at DESC, id DESC LIMIT 1`, stepID).
			Scan(&id, &status, &pid)
	})
	if err != nil {
		t.Fatal(err)
	}
	return
}

// drainEnv is a scheduler with a code step whose pending Run exists.
func drainEnv(t *testing.T) (s *Scheduler, stage *launchStage, halted *bool, runID string) {
	t.Helper()
	tp := newTestProject()
	stage = &launchStage{launched: map[string]bool{}}
	p := tp.project("a")
	p.Code = stage
	s, home := multiEnv(t, p)
	s.d.Procs = launchedPids{stage: stage}
	halted = new(bool)
	s.d.Halted = func() bool { return *halted }
	putInbox(t, home, "a.json", inboxDraft("R-a-1", "s"))
	if handled, err := s.Drafts().Inbox(context.Background()); err != nil || !handled {
		t.Fatalf("inbox = %v, %v", handled, err)
	}
	// The step is dispatched (a Run is created) before the hold begins, as
	// when an earlier stage ended during the drain and the Transition made the
	// next stage's Run.
	if _, err := s.dispatch(context.Background()); err != nil {
		t.Fatal(err)
	}
	runID, status, _ := runOf(t, s, "R-a-1/S1")
	if status != "pending" {
		t.Fatalf("dispatched Run is %s, want pending", status)
	}
	return s, stage, halted, runID
}

// test:scheduler-drain-leaves-run-pending (D-148): while the drain or the
// breaker holds the scheduler, a Run is not marked running (the launch did not
// happen, and a drain waits for running Runs), and it starts normally once the
// hold lifts.
func TestSchedulerDrainLeavesRunPending(t *testing.T) {
	ctx := context.Background()
	s, stage, halted, runID := drainEnv(t)

	*halted = true
	for i := 0; i < 2; i++ {
		if _, err := s.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, status, pid := runOf(t, s, "R-a-1/S1"); status != "pending" || pid != 0 {
		t.Fatalf("held Run is %s (pid %d), want pending without a pid", status, pid)
	}
	if _, err := os.Stat(filepath.Join(s.runDir(runID), recover.LockFileName)); err == nil {
		t.Fatal("a held Run took its launch lock")
	}
	var running int
	if err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT COUNT(*) FROM runs WHERE status = 'running'`).Scan(&running)
	}); err != nil || running != 0 || stage.starts != 0 {
		t.Fatalf("running Runs %d (err %v), starts %d, want none while held", running, err, stage.starts)
	}

	*halted = false
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, status, pid := runOf(t, s, "R-a-1/S1"); status != "running" || pid != 4242 || stage.starts != 1 {
		t.Fatalf("after the hold: Run %s pid %d starts %d, want running with a pid after one launch", status, pid, stage.starts)
	}
}

// test:running-run-needs-process (D-148): work.db cannot hold a model-session
// Run as running without a recorded pid, so marking it before the launch is
// confirmed fails; and a Run that is recorded running but has no launch in
// flight (no lock, no pid.json) is picked up by the next Tick: put back to
// pending while held, relaunched otherwise.
func TestRunningRunNeedsProcess(t *testing.T) {
	ctx := context.Background()
	s, stage, halted, runID := drainEnv(t)

	err := s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE runs SET status = 'running' WHERE id = ?`, runID)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "needs pid") {
		t.Fatalf("marking a coder Run running without a pid: %v, want the D-148 constraint", err)
	}

	execSQL(t, s, `UPDATE runs SET status = 'running', pid = 4242, pid_start = 't0' WHERE id = ?`, runID)
	*halted = true
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, status, _ := runOf(t, s, "R-a-1/S1"); status != "pending" || stage.starts != 0 {
		t.Fatalf("held running Run without a launch: %s, %d starts, want pending and none", status, stage.starts)
	}

	execSQL(t, s, `UPDATE runs SET status = 'running', pid = 4242, pid_start = 't0' WHERE id = ?`, runID)
	*halted = false
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, status, _ := runOf(t, s, "R-a-1/S1"); status != "running" || stage.starts != 1 {
		t.Fatalf("running Run without a launch: %s, %d starts, want one relaunch", status, stage.starts)
	}
}
