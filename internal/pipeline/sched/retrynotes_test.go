package sched

import (
	"context"
	"database/sql"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

type noDiff struct{ Workspace }

func (noDiff) Diff(context.Context, DiffSpec) string { return "" }

// D-111: a coder's context lists the last two earlier coder attempts of the
// step, newest first, with outcome and note; the first attempt has none and
// the reviewer never gets any (ACR-15).
func TestRetryContextCarriesPriorNotes(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	e.s.d.Workspace = noDiff{}
	ctx := context.Background()
	req := model.Requirement{ID: "R-p-1", Kind: "feature", Source: "owner", Priority: "P2", SpecVersion: 1, Branch: "b", Size: "s", Status: "submitted"}
	if err := state.InsertRequirement(ctx, e.s.d.DB, req); err != nil {
		t.Fatal(err)
	}
	step := model.Step{ID: "R-p-1/S1", ReqID: "R-p-1", Type: "build", Goal: "g", State: "running", Stage: "code"}
	if err := state.InsertStep(ctx, e.s.d.DB, e.s.d.Clock, step); err != nil {
		t.Fatal(err)
	}
	addRun := func(id, role, outcome, note string) {
		t.Helper()
		err := e.s.d.DB.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO runs (id, req_id, step_id, role, status, spec_version, dir, config_rev, started_at, outcome, note)
				VALUES (?, 'R-p-1', 'R-p-1/S1', ?, 'ended', 1, 'd', 1, 't', ?, ?)`, id, role, outcome, nullIfEmpty(note))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	brief := func(role string) Brief {
		t.Helper()
		st, err := e.s.loadStep(ctx, "R-p-1/S1")
		if err != nil {
			t.Fatal(err)
		}
		req, err := e.s.loadReq(ctx, "R-p-1")
		if err != nil {
			t.Fatal(err)
		}
		b, err := e.s.contextInput(ctx, st, req, role)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	if got := brief(RoleCoder).Attempts; len(got) != 0 {
		t.Fatalf("first attempt has attempts %v", got)
	}
	addRun("r0", "coder", "check_failed", "oldest note")
	addRun("r1", "coder", "check_failed", "first note")
	addRun("r2", "coder", "check_failed", "second note")
	addRun("r3", "reviewer", "review_changes", "")
	want := []Attempt{{Outcome: "check_failed", Note: "second note"}, {Outcome: "check_failed", Note: "first note"}}
	got := brief(RoleCoder).Attempts
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("attempts = %v, want %v", got, want)
	}
	if got := brief(RoleReviewer).Attempts; len(got) != 0 {
		t.Fatalf("reviewer attempts = %v", got)
	}
}
