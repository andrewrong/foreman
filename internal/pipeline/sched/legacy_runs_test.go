package sched

import (
	"context"
	"database/sql"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

func runStatus(t *testing.T, s *Scheduler, id string) string {
	t.Helper()
	ctx := context.Background()
	var st string
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT status FROM runs WHERE id = ?`, id).Scan(&st)
	})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// test:legacy-live-run-is-reclaimed (D-262): a live (pending or running) run of
// a historic legacy requirement is ended by the reclaim pass, so it cannot block
// Idle or the keeper drain; the runs of a blueprint requirement are left alone.
func TestLegacyLiveRunIsReclaimed(t *testing.T) {
	ctx := context.Background()
	s, _ := multiEnv(t, newTestProject().project("a"))
	for _, c := range []struct {
		id   string
		flow model.Flow
	}{{"R-a-1", model.FlowLegacy}, {"R-a-2", model.FlowBlueprint}} {
		req := model.Requirement{ID: c.id, Kind: "feature", Source: "owner", Priority: "P2", Flow: c.flow, SpecVersion: 1,
			Branch: "b-" + c.id, Size: "s", Status: "submitted", Spec: model.Spec{Goal: "g"}}
		if err := state.InsertRequirement(ctx, s.d.DB, req); err != nil {
			t.Fatal(err)
		}
		execSQL(t, s, `INSERT INTO runs (id, req_id, step_id, role, status, scope, spec_version, dir, config_rev, input, started_at) VALUES (?, ?, NULL, 'coder', 'pending', 'requirement', 1, ?, 0, '{}', '2026-11-01T00:00:00.000000000Z')`,
			"p-"+c.id, c.id, t.TempDir())
		execSQL(t, s, `INSERT INTO runs (id, req_id, step_id, role, status, scope, spec_version, dir, config_rev, input, pid, pid_start, started_at) VALUES (?, ?, NULL, 'coder', 'running', 'requirement', 1, ?, 0, '{}', 4242, 't0', '2026-11-01T00:00:00.000000000Z')`,
			"r-"+c.id, c.id, t.TempDir())
	}
	if _, err := s.reclaim(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"p-R-a-1", "r-R-a-1"} {
		if st := runStatus(t, s, id); st != "killed" {
			t.Errorf("legacy run %s is %s, want killed", id, st)
		}
	}
	if st := runStatus(t, s, "p-R-a-2"); st != "pending" {
		t.Errorf("blueprint pending run is %s, want pending", st)
	}
	if st := runStatus(t, s, "r-R-a-2"); st != "running" {
		t.Errorf("blueprint running run is %s, want running", st)
	}
}
