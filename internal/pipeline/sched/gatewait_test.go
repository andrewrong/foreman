package sched

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/meter"
	"github.com/andrewrong/foreman/internal/spec/model"
)

func gateWaitEnv(t *testing.T) (*Scheduler, *meter.Store, stepRow, reqRow, runRow) {
	t.Helper()
	ctx := context.Background()
	p := newTestProject().project("p")
	p.Slots = Slots{REST: "github/rest", Write: "github/content-create", Merge: "local/slots/merge/p"}
	meters := meter.NewStore()
	s, _ := multiEnvMeters(t, meters, p)
	req := model.Requirement{ID: "R-p-1", Kind: "feature", Source: "owner", Priority: "P2", SpecVersion: 1, Branch: "foreman/R-p-1", Size: "s", Status: "submitted"}
	if err := state.InsertRequirement(ctx, s.d.DB, req); err != nil {
		t.Fatal(err)
	}
	ms := model.Step{ID: "R-p-1/S2", ReqID: "R-p-1", Type: "integrate", Goal: "integrate", State: "queued", Stage: "merge"}
	if err := state.InsertStep(ctx, s.d.DB, s.d.Clock, ms); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `INSERT INTO runs (id, req_id, step_id, role, status, spec_version, dir, config_rev, started_at)
		VALUES ('rm1', 'R-p-1', 'R-p-1/S2', 'merge', 'pending', 1, '/r', 1, '2026-11-01T00:00:00.000000000Z')`)
	rq, err := s.loadReq(ctx, "R-p-1")
	if err != nil {
		t.Fatal(err)
	}
	steps, err := s.stepsOf(ctx, "R-p-1")
	if err != nil {
		t.Fatal(err)
	}
	var st stepRow
	for _, x := range steps {
		if x.ID == "R-p-1/S2" {
			st = x
		}
	}
	return s, meters, st, rq, runRow{ID: "rm1"}
}

func runNote(t *testing.T, s *Scheduler) string {
	t.Helper()
	var note sql.NullString
	err := s.d.DB.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT note FROM runs WHERE id = 'rm1'`).Scan(&note)
	})
	if err != nil {
		t.Fatal(err)
	}
	return note.String
}

// test:merge-gate-wait-reason (D-358): a merge step the Gate keeps waiting
// records why (code:resource) on its pending Run, rewritten only when the
// reason changes, and clears it once the slot is acquired.
func TestMergeGateWaitReason(t *testing.T) {
	ctx := context.Background()
	s, meters, st, rq, run := gateWaitEnv(t)
	now := s.d.Clock.Now()
	meters.IngestBaseHealth("p", false, now)
	if out := s.runMerge(ctx, st, rq, run); !out.Idle {
		t.Fatalf("a red base must leave the merge waiting: %+v", out)
	}
	if got, want := runNote(t, s), "gate: red_base:github/base-health/p"; got != want {
		t.Fatalf("note = %q, want %q", got, want)
	}
	// Throttle: the same reason on the next Tick is not written again.
	execSQL(t, s, `UPDATE runs SET note = 'gate: marker' WHERE id = 'rm1'`)
	s.runMerge(ctx, st, rq, run)
	if got := runNote(t, s); got != "gate: marker" {
		t.Errorf("an unchanged reason was written again: note = %q", got)
	}
	// The reason changes: the note follows.
	meters.IngestBaseHealth("p", true, now)
	s.d.Clock.(*clock.Fake).Advance(24 * time.Hour) // the green reading goes stale
	s.runMerge(ctx, st, rq, run)
	if got := runNote(t, s); got == "gate: marker" || got == "" {
		t.Errorf("a changed reason did not reach the note: %q", got)
	}
	// The base turns green: the merge slot is acquired and the note is gone.
	meters.IngestBaseHealth("p", true, s.d.Clock.Now())
	s.runMerge(ctx, st, rq, run)
	if got := runNote(t, s); got != "" {
		t.Errorf("note after the slot was acquired = %q, want empty", got)
	}
}
