package app

import (
	"bytes"
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/spec/model"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// busyRun makes the requirement (and so its project) have a Run in the given status.
func (r *healthRig) busyRun(req, role, status string) {
	r.t.Helper()
	mustInsertReq(r.t, r.stores.Work, model.Requirement{ID: req, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1,
		Spec: model.Spec{Title: "task " + req, Goal: "g", Change: []string{"c"}, Outcome: []model.Acceptance{
			{ID: "A1", EARS: "x", Verify: model.VerifyTest, VerifyDetail: "d", SandboxOK: true}}},
		Branch: "foreman/" + req, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS})
	err := r.stores.Work.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO runs (id, req_id, role, status, spec_version, dir, config_rev, started_at, pid, pid_start)
			VALUES (?, ?, ?, ?, 1, 'x', 1, '2026-12-20T00:00:00Z', 4242, 't0')`, "r-"+req, req, role, status)
		return err
	})
	if err != nil {
		r.t.Fatal(err)
	}
}

// pauseA checks project a at head h1 with an environment failure, so its gate
// is closed, then moves the default branch to h2.
func (r *healthRig) pauseA(h1, h2 string) {
	r.t.Helper()
	r.script.head = h1
	r.script.broken[h1] = true
	if !r.app.HealthTick(context.Background(), &bytes.Buffer{}) || r.app.Projects[0].health.Open() {
		r.t.Fatal("setup: project a was not paused by an environment failure")
	}
	r.script.head = h2
	r.script.runs = nil
}

// D-552: a paused project's recheck must not wait for other projects' runs,
// or a busy neighbour keeps it paused for ever.
func TestHealthTickRechecksPausedProjectWhileOthersBusy(t *testing.T) {
	t.Parallel()
	r := newHealthRig(t)
	r.pauseA("a1a1a1a1a1a1a1a1", "a2a2a2a2a2a2a2a2")
	r.busyRun("R-b-1", "coder", "running")
	if !r.app.HealthTick(context.Background(), &bytes.Buffer{}) {
		t.Fatal("a paused project was not rechecked while another project has a coder running")
	}
	if len(r.script.runs) != 1 || r.script.runs[0] != "a2a2a2a2a2a2a2a2" {
		t.Errorf("checked heads %q, want the new head", r.script.runs)
	}
	if !r.app.Projects[0].health.Open() {
		t.Error("project a still paused after a passing recheck")
	}
}

func TestHealthTickPausedProjectWaitsForOwnRuns(t *testing.T) {
	t.Parallel()
	r := newHealthRig(t)
	r.pauseA("a1a1a1a1a1a1a1a1", "a2a2a2a2a2a2a2a2")
	r.busyRun("R-a-1", "ci_watch", "running")
	if r.app.HealthTick(context.Background(), &bytes.Buffer{}) || len(r.script.runs) != 0 {
		t.Errorf("recheck ran with the project's own run active: %q", r.script.runs)
	}
}

func TestHealthTickRoutineCheckStillWaitsForGlobalIdle(t *testing.T) {
	t.Parallel()
	r := newHealthRig(t)
	ctx := context.Background()
	if !r.app.HealthTick(ctx, &bytes.Buffer{}) { // first check passes
		t.Fatal("setup: first check not made")
	}
	r.clk.Advance(25 * time.Hour)
	r.script.head = "a2a2a2a2a2a2a2a2"
	r.script.runs = nil
	r.busyRun("R-b-1", "coder", "running")
	if r.app.HealthTick(ctx, &bytes.Buffer{}) || len(r.script.runs) != 0 {
		t.Fatalf("routine check ran while another project had a run: %q", r.script.runs)
	}
	if err := r.stores.Work.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec(`UPDATE runs SET status = 'ended'`); return err }); err != nil {
		t.Fatal(err)
	}
	if !r.app.HealthTick(ctx, &bytes.Buffer{}) || len(r.script.runs) != 1 {
		t.Errorf("routine check did not run once idle: %q", r.script.runs)
	}
}

// A routine check blocked by the global idle gate must not hide a paused
// project after it in the list.
func TestHealthTickBlockedRoutineDoesNotSkipPausedProject(t *testing.T) {
	t.Parallel()
	r := newHealthRig(t)
	ctx := context.Background()
	var bRuns []string
	failing := true
	hb := &failure.Health{DB: r.stores.Global, Clock: r.clk, Project: "b", Config: "cfg-1", Enabled: true,
		Head: func(context.Context) (string, bool, error) { return "b2b2b2b2b2b2b2b2", true, nil },
		Run: func(_ context.Context, sha string) (stagecheck.Health, error) {
			bRuns = append(bRuns, sha)
			if failing {
				return stagecheck.Health{Head: sha, Env: true, Command: []string{"go", "test"}, LogTail: "bind: operation not permitted"}, nil
			}
			return stagecheck.Health{OK: true, Head: sha}, nil
		}}
	if err := hb.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := hb.Check(ctx, "b1b1b1b1b1b1b1b1"); err != nil || hb.Open() {
		t.Fatalf("setup: project b not paused (err %v)", err)
	}
	failing = false
	bRuns = nil
	r.app.Projects[1].health = hb
	r.busyRun("R-c-1", "coder", "running") // blocks a's routine first check, not b's recheck
	if !r.app.HealthTick(ctx, &bytes.Buffer{}) {
		t.Fatal("tick made no check")
	}
	if len(bRuns) != 1 || len(r.script.runs) != 0 || !hb.Open() {
		t.Errorf("b runs %q, a runs %q, b open %v; want only b rechecked", bRuns, r.script.runs, hb.Open())
	}
}

func TestStartHealthDoesNotStartSecondCheck(t *testing.T) {
	t.Parallel()
	r := newHealthRig(t)
	r.app.healthBusy.Store(true)
	r.app.startHealth(context.Background(), &bytes.Buffer{})
	r.app.healthWG.Wait()
	if len(r.script.runs) != 0 {
		t.Errorf("a second check started while one was running: %q", r.script.runs)
	}
}
