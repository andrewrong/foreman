package sched

import (
	"context"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:repair-handoff-brief (D-301): the coder brief of the first session of a
// repair round carries the round, the event that opened it and the branch
// diffstat against the base; any other coder session and any reviewer has none.
func TestRepairHandoffBrief(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	ws := &packetWorkspace{}
	e.s.d.Workspace = ws
	ctx := context.Background()
	req := model.Requirement{ID: "R-p-4", Kind: "feature", Source: "owner", Priority: "P2", SpecVersion: 1, Branch: "b", Size: "s", Status: "submitted",
		Spec: model.Spec{Outcome: []model.Acceptance{{ID: "A1", EARS: "sums", Verify: model.VerifyTest, VerifyDetail: "TestSum"}}}}
	if err := state.InsertRequirement(ctx, e.s.d.DB, req); err != nil {
		t.Fatal(err)
	}
	step := model.Step{ID: "R-p-4/S1", ReqID: "R-p-4", Type: "build", Goal: "g", Acceptance: []string{"A1"}, State: "running", Stage: "code"}
	if err := state.InsertStep(ctx, e.s.d.DB, e.s.d.Clock, step); err != nil {
		t.Fatal(err)
	}
	st, _ := e.s.loadStep(ctx, "R-p-4/S1")
	rq, _ := e.s.loadReq(ctx, "R-p-4")
	brief := func(role string) Brief {
		b, err := e.s.contextInput(ctx, st, rq, role)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if brief(RoleCoder).Handoff != nil {
		t.Fatal("a plain coder session got a handoff")
	}
	execSQL(t, e.s, `UPDATE requirements SET bp = '{"state":"coding","fresh_repair":true,"repair_kind":"ci_fail","repair_rounds":2}' WHERE id = 'R-p-4'`)
	h := brief(RoleCoder).Handoff
	if h == nil || h.Kind != "ci_fail" || h.Round != 2 || h.Stat != " a.go | 2 +-" {
		t.Fatalf("handoff = %+v", h)
	}
	if n := len(ws.specs); n != 1 || ws.specs[0].Branch != "b" || ws.specs[0].Base != "" {
		t.Errorf("the stat must be the requirement branch against the default branch: %+v", ws.specs)
	}
	if brief(RoleReviewer).Handoff != nil {
		t.Error("the reviewer got a handoff")
	}
	execSQL(t, e.s, `UPDATE requirements SET bp = '{"state":"coding","repair_kind":"ci_fail","repair_rounds":2}' WHERE id = 'R-p-4'`)
	if brief(RoleCoder).Handoff != nil {
		t.Error("a continue session inside the round got a handoff")
	}
}
