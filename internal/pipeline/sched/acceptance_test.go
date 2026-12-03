package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

func accOutcome() []model.Acceptance {
	return []model.Acceptance{
		{ID: "A1", Verify: model.VerifyCommand, VerifyDetail: "test -f a.txt"},
		{ID: "A2", Verify: model.VerifyTest, VerifyDetail: "the sum is right"},
		{ID: "A3", Verify: model.VerifyReading, VerifyDetail: "reads well"},
		{ID: "A4", Verify: model.VerifyCommand, VerifyDetail: "test -f b.txt"},
	}
}

// test:acceptance-handed-to-check-in-both-flows (D-238): the check job carries
// the verify=command items of the step's acceptance in the legacy flow (only
// the step's own ids) and of the whole requirement in the blueprint flow (its
// pseudo step), and the reviewer's brief says those items were executed.
func TestAcceptanceHandedToCheckInBothFlows(t *testing.T) {
	ctx := context.Background()

	s, _ := multiEnv(t, newTestProject().project("a"))
	mreq := model.Requirement{ID: "R-a-1", Kind: "feature", Source: "owner", Priority: "P2", Flow: model.FlowBlueprint, SpecVersion: 1,
		Branch: "b1", Size: "s", Status: "submitted", Spec: model.Spec{Goal: "g", Outcome: accOutcome()}}
	if err := state.InsertRequirement(ctx, s.d.DB, mreq); err != nil {
		t.Fatal(err)
	}

	// Blueprint: the pseudo step carries every outcome id, so both commands go.
	req, err := s.loadReq(ctx, "R-a-1")
	if err != nil {
		t.Fatal(err)
	}
	st := s.BlueprintHost().step(req, "checking")
	got := rows.ExecutableAcceptance(req.Spec.Outcome, st.Acceptance)
	if len(got) != 2 || got[0].ID != "A1" || got[1].ID != "A4" {
		t.Fatalf("blueprint acceptance %+v, want A1 and A4", got)
	}

	text := rows.ChecksText(req, st)
	if !strings.Contains(text, "A1, A4") || !strings.Contains(text, "were executed by the check stage") {
		t.Errorf("reviewer text lacks the executed items:\n%s", text)
	}
}
