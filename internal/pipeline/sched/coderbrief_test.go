package sched

import (
	"context"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:coder-brief-carries-change-and-verify-detail (D-182): the coder's brief
// has spec.change and the verify kind and detail of the step's acceptance (not
// of the other acceptances); a size-s requirement has no planner to relay them.
func TestCoderBriefCarriesChangeAndVerifyDetail(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	ctx := context.Background()
	req := model.Requirement{ID: "R-c-1", Kind: "feature", Source: "owner", Priority: "P2", SpecVersion: 1, Branch: "b", Size: "s", Status: "submitted",
		Spec: model.Spec{Change: []string{"mise.toml: add the tool line"}, Outcome: []model.Acceptance{
			{ID: "A1", EARS: "the system shall add", Verify: model.VerifyTest, VerifyDetail: "grep tool mise.toml"},
			{ID: "A2", EARS: "the system shall sub", Verify: model.VerifyTest, VerifyDetail: "TestSub"}}}}
	if err := state.InsertRequirement(ctx, e.s.d.DB, req); err != nil {
		t.Fatal(err)
	}
	step := model.Step{ID: "R-c-1/S1", ReqID: "R-c-1", Type: "build", Goal: "g", Acceptance: []string{"A1"}, State: "running", Stage: "code"}
	if err := state.InsertStep(ctx, e.s.d.DB, e.s.d.Clock, step); err != nil {
		t.Fatal(err)
	}
	st, err := e.s.loadStep(ctx, "R-c-1/S1")
	if err != nil {
		t.Fatal(err)
	}
	rq, err := e.s.loadReq(ctx, "R-c-1")
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.s.contextInput(ctx, st, rq, RoleCoder)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Change) != 1 || b.Change[0] != "mise.toml: add the tool line" {
		t.Errorf("Change = %v", b.Change)
	}
	if len(b.StepAcceptance) != 1 || b.StepAcceptance[0].ID != "A1" || b.StepAcceptance[0].Verify != "test" || b.StepAcceptance[0].VerifyDetail != "grep tool mise.toml" {
		t.Errorf("StepAcceptance = %+v", b.StepAcceptance)
	}
}
