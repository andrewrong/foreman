package sched

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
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

// volStage is a non-session stage that fails the way the volume loss makes it
// fail: an infra event (L0 check) or an error (setup, merge).
type volStage struct {
	ev  model.Event
	err error
	n   int
}

func (c *volStage) Run(context.Context, CheckJob) (model.Event, error) { c.n++; return c.ev, c.err }

// volumeCheckRig is a requirement whose check Run (pending) is driven through
// execute, the dispatcher every stage goes through.
func volumeCheckRig(t *testing.T, stage *volStage, text func(context.Context, string) (string, bool)) (*Scheduler, func() model.Outcome) {
	t.Helper()
	s, _ := codeRoundEnv(t, 0, nil)
	s.pj("R-p-1").Check = stage
	s.d.Watch.VolumeText = text
	s.d.Spawn = func(f func()) { f() } // the check ends inside the call that starts it
	execSQL(t, s, `UPDATE steps SET stage = 'check' WHERE id = 'R-p-1/S1'`)
	execSQL(t, s, `INSERT INTO runs (id, req_id, role, status, pid, pid_start, spec_version, dir, config_rev, started_at)
		VALUES ('rc', 'R-p-1', 'coder', 'pending', 4242, 'x', 1, ?, 1, '2026-11-01T00:00:00.000000000Z')`, t.TempDir())
	ctx := context.Background()
	return s, func() model.Outcome {
		st, err := s.loadStep(ctx, "R-p-1/S1")
		if err != nil {
			t.Fatal(err)
		}
		req, err := s.loadReq(ctx, "R-p-1")
		if err != nil {
			t.Fatal(err)
		}
		out := s.execute(ctx, st, req, runRow{ID: "rc"})
		return out
	}
}

func volCheckStatus(t *testing.T, s *Scheduler) string {
	t.Helper()
	var st string
	if err := s.d.DB.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT status || '|' || COALESCE(note, '') FROM runs WHERE id = 'rc'`).Scan(&st)
	}); err != nil {
		t.Fatal(err)
	}
	return st
}

// test:scheduler-volume-loss-requeues-stage-failures (D-542 1, 4): an L0 check
// that failed with an infra event, or a stage that failed with an error, while
// the daemon's own probe is denied, is requeued: no event and no error reach
// the step (no infra count, no attempt), the Run is pending again with the
// reason, the requeue is counted and bounded.
func TestSchedulerVolumeLossRequeuesStageFailures(t *testing.T) {
	infra := model.Event{Name: model.EventInfra, Detail: "environment: operation not permitted in go test ./...", LogTail: "open /vol/proj/go.mod: operation not permitted"}
	t.Run("L0 infra event", func(t *testing.T) {
		var asked []string
		stage := &volStage{ev: infra}
		s, run := volumeCheckRig(t, stage, func(_ context.Context, text string) (string, bool) {
			asked = append(asked, text)
			return "operation not permitted at /vol/proj", true
		})
		out := run()
		if out.Event != nil || out.Err != nil {
			t.Fatalf("outcome = %+v, want nothing for the step", out)
		}
		if got := volCheckStatus(t, s); got != "pending|volume: operation not permitted at /vol/proj" {
			t.Fatalf("run = %q", got)
		}
		if len(asked) != 1 || !strings.Contains(asked[0], "/vol/proj/go.mod") {
			t.Fatalf("the monitor was asked %q, want the check's failure text", asked)
		}
		for i := 1; i < volumeRequeueMax; i++ { // requeues 2 and 3
			execSQL(t, s, `UPDATE runs SET status = 'running', pid = 4242, pid_start = 'x' WHERE id = 'rc'`)
			if out := run(); out.Event != nil {
				t.Fatalf("requeue %d: event %+v", i+1, out.Event)
			}
		}
		execSQL(t, s, `UPDATE runs SET status = 'running', pid = 4242, pid_start = 'x' WHERE id = 'rc'`)
		if out := run(); out.Event == nil || out.Event.Name != model.EventInfra {
			t.Fatalf("after the bound the infra event must reach the step, got %+v", out)
		}
	})
	t.Run("stage error", func(t *testing.T) {
		stage := &volStage{err: errors.New("git worktree add /vol/proj/wt: operation not permitted")}
		s, run := volumeCheckRig(t, stage, func(context.Context, string) (string, bool) { return "denied", true })
		if out := run(); out.Err != nil || out.Event != nil {
			t.Fatalf("outcome = %+v, want the error held back", out)
		}
		if got := volCheckStatus(t, s); got != "pending|volume: denied" {
			t.Fatalf("run = %q", got)
		}
	})
	t.Run("not confirmed by the daemon's probe", func(t *testing.T) {
		stage := &volStage{ev: infra}
		_, run := volumeCheckRig(t, stage, func(context.Context, string) (string, bool) { return "", false })
		if out := run(); out.Event == nil || out.Event.Name != model.EventInfra {
			t.Fatalf("a sandbox-only refusal must stay an infra event, got %+v", out)
		}
	})
}
