package sched

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:tier-leaves-a-launched-run-alone (D-651): the host reports a run as
// launched from the moment its launch lock is taken, before any pid.
func TestBPHostLaunched(t *testing.T) {
	h := BPHost{&Scheduler{d: Deps{Home: t.TempDir()}}}
	if h.Launched("r1") {
		t.Fatal("launched before the lock was taken")
	}
	if err := recover.TakeLock(h.Dir("r1"), time.Unix(1_800_000_000, 0), 1); err != nil {
		t.Fatal(err)
	}
	if !h.Launched("r1") || h.Launched("r2") {
		t.Fatal("only the run holding the lock is launched")
	}
	// Any other stat error must not read as "not launched": r3 is a file here.
	testkit.WriteFile(t, h.Dir("r3"), "not a directory")
	if !h.Launched("r3") {
		t.Fatal("an unreadable run directory read as not launched")
	}
}

// test:tier-leaves-a-launched-run-alone (D-651): a run put back to pending keeps
// no pid, so the next launch is not taken for started before it is.
func TestPendingRunKeepsNoPid(t *testing.T) {
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	s := &Scheduler{d: Deps{DB: workDB(t, clk), Clock: clk}}
	req := model.Requirement{ID: "R-1", Kind: "feature", Source: "owner", Priority: "P2", Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "b", Size: "s", Status: "submitted", Spec: model.Spec{Goal: "g"}}
	if err := state.InsertRequirement(context.Background(), s.d.DB, req); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `INSERT INTO runs (id, req_id, role, status, spec_version, dir, config_rev, pid, pid_start, started_at)
		VALUES ('r1', 'R-1', 'coder', 'running', 1, 'd', 0, 7, 's', '2026-11-01T00:00:00Z')`)
	if err := s.setRunStatus(context.Background(), "r1", "running", "pending"); err != nil {
		t.Fatal(err)
	}
	var pid, start sql.NullString
	if err := s.d.DB.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT pid, pid_start FROM runs WHERE id = 'r1'`).Scan(&pid, &start)
	}); err != nil {
		t.Fatal(err)
	}
	if pid.Valid || start.Valid {
		t.Fatalf("pid %v start %v left on a pending run", pid, start)
	}
}
