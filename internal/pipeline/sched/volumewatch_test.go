package sched

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// volumeRig is a Scheduler with one running coder Run whose session has exited
// and left only a stdout.log that says the volume refused it.
func volumeRig(t *testing.T, end func(ctx context.Context, runDir string) (string, bool)) (*Scheduler, *timeoutStage, SessionJob) {
	t.Helper()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	s := &Scheduler{d: Deps{DB: workDB(t, clk), Clock: clk, Procs: &livePids{killed: 1}, Watch: RunWatch{VolumeEnd: end}}}
	ctx := context.Background()
	req := model.Requirement{ID: "R-v-1", Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/R-v-1", Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "t", Goal: "g"}}
	if err := state.InsertRequirement(ctx, s.d.DB, req); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	execSQL(t, s, `INSERT INTO runs (id, req_id, role, status, pid, pid_start, spec_version, dir, config_rev, started_at)
		VALUES ('rv', 'R-v-1', 'coder', 'running', 4242, 'x', 1, ?, 1, '2026-11-01T00:00:00.000000000Z')`, dir)
	appendTo(t, filepath.Join(dir, "stdout.log"), "{\"type\":\"result\",\"is_error\":true,\"result\":\"open /vol/proj/x.go: operation not permitted\"}\n")
	return s, &timeoutStage{}, SessionJob{RunID: "rv", StepID: "R-v-1/S1", Role: RoleCoder, RunDir: dir}
}

func volRunStatus(t *testing.T, s *Scheduler) string {
	t.Helper()
	var st string
	err := s.d.DB.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT status || '|' || COALESCE(note, '') FROM runs WHERE id = 'rv'`).Scan(&st)
	})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// test:scheduler-volume-loss-requeues-run (D-542 1): a session that ended
// because foreman lost the volume is not a failure of the step: no event (so no
// infra count and no coder attempt), the Run goes back to pending with its logs
// kept aside and a note that says why.
func TestSchedulerVolumeLossRequeuesRun(t *testing.T) {
	s, stage, job := volumeRig(t, func(_ context.Context, runDir string) (string, bool) {
		if _, err := os.Stat(filepath.Join(runDir, "stdout.log")); err != nil {
			t.Errorf("the hook must see the session's stream: %v", err)
		}
		return "open /vol/proj/x.go: operation not permitted", true
	})
	ev, done, err := s.driveSession(context.Background(), stage, job)
	if err != nil || done || ev.Name != "" {
		t.Fatalf("driveSession = %+v, %v, %v; want no event", ev, done, err)
	}
	if stage.collected != 0 {
		t.Fatal("the stage collected a result the session never made")
	}
	if got := volRunStatus(t, s); got != "pending|volume: open /vol/proj/x.go: operation not permitted" {
		t.Fatalf("run = %q", got)
	}
	for _, f := range []string{"volume-stdout.log"} {
		if _, err := os.Stat(filepath.Join(job.RunDir, f)); err != nil {
			t.Errorf("%s not kept: %v", f, err)
		}
	}
	if _, err := os.Stat(filepath.Join(job.RunDir, "stdout.log")); err == nil {
		t.Error("stdout.log still there: the next launch would read the old failure")
	}
}

// test:scheduler-volume-requeue-bounded (D-542 4): a volume that keeps failing
// does not loop one Run forever; after volumeRequeueMax requeues the session end
// takes the ordinary path (infra, which has its own cap).
func TestSchedulerVolumeRequeueBounded(t *testing.T) {
	calls := 0
	s, stage, job := volumeRig(t, func(context.Context, string) (string, bool) { calls++; return "denied", true })
	for i := 0; i < volumeRequeueMax; i++ {
		if _, _, err := s.driveSession(context.Background(), stage, job); err != nil {
			t.Fatal(err)
		}
		if got := volRunStatus(t, s); got[:7] != "pending" {
			t.Fatalf("requeue %d: run = %q", i, got)
		}
		execSQL(t, s, `UPDATE runs SET status = 'running' WHERE id = 'rv'`)
		appendTo(t, filepath.Join(job.RunDir, "stdout.log"), "operation not permitted\n")
	}
	calls = 0
	if _, _, err := s.driveSession(context.Background(), stage, job); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatal("hook asked again after the bound")
	}
	if stage.collected != 1 {
		t.Fatalf("collected = %d, want the ordinary path after the bound", stage.collected)
	}
}
