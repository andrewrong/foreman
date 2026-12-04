package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:reviewer-brief-has-red-green-warning (D-300): the reviewer's brief carries
// the red-green warning lines of the requirement's latest ended check run (its
// note), not the other lines of that note, and a coder's brief has none.
func TestReviewerBriefHasRedGreenWarning(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	e.s.d.Workspace = &packetWorkspace{}
	ctx := context.Background()
	req := model.Requirement{ID: "R-p-3", Kind: "feature", Source: "owner", Priority: "P2", SpecVersion: 1, Branch: "b", Size: "s", Status: "submitted",
		Spec: model.Spec{Outcome: []model.Acceptance{{ID: "A1", EARS: "sums", Verify: model.VerifyTest, VerifyDetail: "TestSum"}}}}
	if err := state.InsertRequirement(ctx, e.s.d.DB, req); err != nil {
		t.Fatal(err)
	}
	step := model.Step{ID: "R-p-3/S1", ReqID: "R-p-3", Type: "build", Goal: "g", Acceptance: []string{"A1"}, State: "running", Stage: "review"}
	if err := state.InsertStep(ctx, e.s.d.DB, e.s.d.Clock, step); err != nil {
		t.Fatal(err)
	}
	insert := func(id, note string) {
		execSQL(t, e.s, `INSERT INTO runs (id, req_id, step_id, role, status, scope, spec_version, dir, config_rev, started_at, ended_at, outcome, note)
			VALUES (?, 'R-p-3', NULL, 'check', 'ended', 'requirement', 1, 'd', 0, '2026-11-01T00:00:00.000000000Z', '2026-11-01T00:00:01.000000000Z', 'ok', ?)`, id, note)
	}
	insert("r1", "red-green not proven: old verdict")
	insert("r2", "L0 pass\nred-green not proven: test TestSum at abc123 already passes\nNo-Red (the coder's reason why red was not possible): pinned contract")
	st, _ := e.s.loadStep(ctx, "R-p-3/S1")
	rq, _ := e.s.loadReq(ctx, "R-p-3")
	b, err := e.s.contextInput(ctx, st, rq, RoleReviewer)
	if err != nil {
		t.Fatal(err)
	}
	want := "red-green not proven: test TestSum at abc123 already passes|No-Red (the coder's reason why red was not possible): pinned contract"
	if strings.Join(b.RedGreenWarning, "|") != want {
		t.Errorf("brief.RedGreenWarning = %q; want %q", b.RedGreenWarning, want)
	}
	c, err := e.s.contextInput(ctx, st, rq, RoleCoder)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.RedGreenWarning) != 0 {
		t.Errorf("a coder brief carries the warning: %v", c.RedGreenWarning)
	}
}
