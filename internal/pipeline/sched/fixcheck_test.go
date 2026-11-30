package sched

import (
	"context"
	"database/sql"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// mergingCheck passes every check and, like the real stage, merges the step
// back when the job asks for it.
type mergingCheck struct{ jobs []CheckJob }

func (c *mergingCheck) Run(_ context.Context, j CheckJob) (model.Event, error) {
	c.jobs = append(c.jobs, j)
	ev := model.Event{Name: model.EventCheckPass, Head: "head1"}
	if j.MergeBack != nil {
		ev.Merged = "merged1"
	}
	return ev, nil
}

func execRow(t *testing.T, s *Scheduler, q string, dst ...any) {
	t.Helper()
	err := s.d.DB.Read(context.Background(), func(tx *sql.Tx) error { return tx.QueryRow(q).Scan(dst...) })
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// fixCheckEnv has one done build step and one step of type typ running its check.
func fixCheckEnv(t *testing.T, typ string, chk CheckStage) *Scheduler {
	t.Helper()
	p := newTestProject().project("a")
	p.Check = chk
	s, _ := multiEnv(t, p)
	ctx := context.Background()
	req := model.Requirement{ID: "R-a-1", Kind: "feature", Source: "owner", Priority: "P2", SpecVersion: 1, Branch: "foreman/R-a-1", Size: "s", Status: "submitted"}
	if err := state.InsertRequirement(ctx, s.d.DB, req); err != nil {
		t.Fatal(err)
	}
	for _, st := range []model.Step{
		{ID: "R-a-1/S1", ReqID: "R-a-1", Type: "build", Goal: "g", State: "done", Stage: "review"},
		{ID: "R-a-1/S2", ReqID: "R-a-1", Type: model.StepType(typ), Goal: "g2", State: "running", Stage: "check"},
	} {
		if err := state.InsertStep(ctx, s.d.DB, s.d.Clock, st); err != nil {
			t.Fatal(err)
		}
	}
	execSQL(t, s, `INSERT INTO runs (id, req_id, step_id, role, status, spec_version, dir, config_rev, started_at)
		VALUES ('rc2', 'R-a-1', 'R-a-1/S2', 'check', 'pending', 1, 'd', 1, '2026-11-28T09:57:00.000000000Z')`)
	return s
}

// test:fix-step-check-merges-back-and-skips-review (D-162): a fix step in a
// requirement that has an integrate review ahead is merged back by its own
// check and is done after it (S41f), with the merge-back commit recorded; the
// same check of a build step asks for no merge-back and goes to its review.
func TestFixStepCheckMergesBackAndSkipsReview(t *testing.T) {
	for _, tc := range []struct {
		typ, state, stage string
		wantMerge         bool
	}{{"fix", "done", "check", true}, {"build", "queued", "review", false}} {
		chk := &mergingCheck{}
		s := fixCheckEnv(t, tc.typ, chk)
		if _, err := s.Tick(context.Background()); err != nil {
			t.Fatalf("%s: %v", tc.typ, err)
		}
		if len(chk.jobs) != 1 || (chk.jobs[0].MergeBack != nil) != tc.wantMerge {
			t.Fatalf("%s: check jobs %+v, want merge-back %v", tc.typ, chk.jobs, tc.wantMerge)
		}
		var st, stage string
		var commit *string
		execRow(t, s, `SELECT state, stage, commit_sha FROM steps WHERE id = 'R-a-1/S2'`, &st, &stage, &commit)
		if st != tc.state || stage != tc.stage {
			t.Errorf("%s step is %s/%s, want %s/%s", tc.typ, st, stage, tc.state, tc.stage)
		}
		if tc.wantMerge && (commit == nil || *commit != "merged1") {
			t.Errorf("fix step commit_sha = %v, want the merge-back commit", commit)
		}
		if tc.wantMerge {
			if mb := chk.jobs[0].MergeBack; mb.StepID != "R-a-1/S2" || mb.SessionBranch != "foreman/R-a-1" {
				t.Errorf("merge-back job = %+v", mb)
			}
		}
	}
}

// test:fix-step-makes-requirement-multi-step (D-162): a requirement with a fix step is never "single step", so the integrate
// review (S30) always follows a fix step: the precondition of S41f.
func TestFixStepMakesRequirementMultiStep(t *testing.T) {
	build := stepRow{ID: "S1", Type: "build", State: "done"}
	if got := singleStep([]stepRow{build, {ID: "S2", Type: "integrate", State: "waiting"}}); got != "one" {
		t.Fatalf("a lone build step is single_step %q, want one", got)
	}
	if got := singleStep([]stepRow{build, {ID: "S2", Type: "fix", State: "done"}, {ID: "S3", Type: "integrate", State: "waiting"}}); got != "many" {
		t.Errorf("a requirement with a fix step is single_step %q, want many", got)
	}
}
