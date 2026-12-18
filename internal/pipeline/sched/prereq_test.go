package sched

import (
	"context"
	"database/sql"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:coder-brief-lists-merged-prerequisites (D-512): the coder's brief names
// the merged `after` prerequisites with their merge commit; an open prerequisite
// and the reviewer's brief carry none.
func TestCoderBriefListsMergedPrerequisites(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	ctx := context.Background()
	add := func(id string, after []model.After) {
		req := model.Requirement{ID: id, Kind: "feature", Source: "owner", Priority: "P2", SpecVersion: 1, Branch: "b", Size: "s", Status: "submitted", After: after,
			Spec: model.Spec{Outcome: []model.Acceptance{{ID: "A1", EARS: "the system shall add", Verify: model.VerifyTest, VerifyDetail: "T"}}}}
		if err := state.InsertRequirement(ctx, e.s.d.DB, req); err != nil {
			t.Fatal(err)
		}
	}
	add("R-pre-1", nil)
	add("R-pre-2", nil)
	add("R-main", model.AfterOf([]string{"R-pre-1", "R-pre-2"}))
	err := e.s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`INSERT INTO pull_requests (req_id, head_branch, state) VALUES ('R-pre-1', 'b', 'merged')`,
			`INSERT INTO pull_requests (req_id, head_branch, state) VALUES ('R-pre-2', 'b', 'open')`,
			`INSERT INTO req_live (req_id, project, merged_at, merge_sha) VALUES ('R-pre-1', 'p', '2026-12-18T01:36:39Z', 'c535d8d4')`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := state.InsertStep(ctx, e.s.d.DB, e.s.d.Clock, model.Step{ID: "R-main/S1", ReqID: "R-main", Type: "build", Goal: "g", Acceptance: []string{"A1"}, State: "running", Stage: "code"}); err != nil {
		t.Fatal(err)
	}
	st, err := e.s.loadStep(ctx, "R-main/S1")
	if err != nil {
		t.Fatal(err)
	}
	rq, err := e.s.loadReq(ctx, "R-main")
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.s.contextInput(ctx, st, rq, RoleCoder)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Prereqs) != 1 || b.Prereqs[0].ID != "R-pre-1" || b.Prereqs[0].SHA != "c535d8d4" {
		t.Errorf("Prereqs = %+v, want only the merged R-pre-1 with its merge commit", b.Prereqs)
	}
}
