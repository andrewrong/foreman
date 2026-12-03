package sched

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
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

func runOf(t *testing.T, s *Scheduler, reqID string) (id, status string, pid int) {
	t.Helper()
	err := s.d.DB.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT id, status, COALESCE(pid, 0) FROM runs WHERE req_id = ? ORDER BY started_at DESC, id DESC LIMIT 1`, reqID).
			Scan(&id, &status, &pid)
	})
	if err != nil {
		t.Fatal(err)
	}
	return
}

// drainEnv is a scheduler with a blueprint requirement in coding whose pending
// coder Run exists. exec drives that Run the way the blueprint executor does.
func drainEnv(t *testing.T) (s *Scheduler, stage *launchStage, halted *bool, exec func() error) {
	t.Helper()
	tp := newTestProject()
	stage = &launchStage{launched: map[string]bool{}}
	p := tp.project("a")
	p.Code = stage
	s, _ = multiEnv(t, p)
	s.d.Procs = launchedPids{stage: stage}
	halted = new(bool)
	s.d.Halted = func() bool { return *halted }
	ctx := context.Background()
	req := model.Requirement{ID: "R-a-1", Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/R-a-1", Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "t", Goal: "g"}}
	if err := state.InsertRequirement(ctx, s.d.DB, req); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `INSERT INTO runs (id, req_id, step_id, role, status, scope, spec_version, dir, config_rev, input, started_at)
		VALUES ('r1', 'R-a-1', NULL, 'coder', 'pending', 'requirement', 1, ?, 0, '{}', '2026-11-01T00:00:00.000000000Z')`, s.runDir("r1"))
	exec = func() error {
		_, err := BPHost{s}.Exec(ctx, "R-a-1", "r1", "coding")
		return err
	}
	return s, stage, halted, exec
}

// test:scheduler-drain-leaves-run-pending (D-148): while the drain or the
// breaker holds the scheduler, a Run is not marked running (the launch did not
// happen, and a drain waits for running Runs), and it starts normally once the
// hold lifts.
func TestSchedulerDrainLeavesRunPending(t *testing.T) {
	s, stage, halted, exec := drainEnv(t)
	*halted = true
	for i := 0; i < 2; i++ {
		if err := exec(); err != nil {
			t.Fatal(err)
		}
	}
	if _, status, pid := runOf(t, s, "R-a-1"); status != "pending" || pid != 0 {
		t.Fatalf("held Run is %s (pid %d), want pending without a pid", status, pid)
	}
	if _, err := os.Stat(filepath.Join(s.runDir("r1"), recover.LockFileName)); err == nil {
		t.Fatal("a held Run took its launch lock")
	}
	if stage.starts != 0 {
		t.Fatalf("starts %d, want none while held", stage.starts)
	}
	*halted = false
	if err := exec(); err != nil {
		t.Fatal(err)
	}
	if _, status, pid := runOf(t, s, "R-a-1"); status != "running" || pid != 4242 || stage.starts != 1 {
		t.Fatalf("after the hold: Run %s pid %d starts %d, want running with a pid after one launch", status, pid, stage.starts)
	}
}

// test:running-run-needs-process (D-148): work.db cannot hold a model-session
// Run as running without a recorded pid, so marking it before the launch is
// confirmed fails.
func TestRunningRunNeedsProcess(t *testing.T) {
	s, _, _, _ := drainEnv(t)
	err := s.d.DB.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE runs SET status = 'running' WHERE id = 'r1'`)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "needs pid") {
		t.Fatalf("marking a coder Run running without a pid: %v, want the D-148 constraint", err)
	}
}

// test:wait-cause-logged-on-change (D-186): a Run held back by a drain is
// logged once with its cause however many Ticks it stays held, and once more
// when the launch ends the wait.
func TestWaitCauseLoggedOnChange(t *testing.T) {
	s, _, halted, exec := drainEnv(t)
	var buf bytes.Buffer
	s.d.Log = slog.New(slog.NewJSONHandler(&buf, nil))
	*halted = true
	for i := 0; i < 3; i++ {
		if err := exec(); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(buf.String(), `"event":"wait_cause"`); n != 1 {
		t.Fatalf("%d wait_cause lines while held, want 1:\n%s", n, buf.String())
	}
	*halted = false
	for i := 0; i < 3; i++ {
		if err := exec(); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(buf.String(), `"event":"wait_cause"`); n != 2 {
		t.Fatalf("%d wait_cause lines after the launch, want 2:\n%s", n, buf.String())
	}
}
