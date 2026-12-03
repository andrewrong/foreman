package sched

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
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

	// Legacy: a step that lists A1 and A2 only gets A1.
	spec, _ := json.Marshal(model.Spec{Goal: "g", Outcome: accOutcome()})
	chk := &mergingCheck{}
	s := fixCheckEnv(t, "build", chk)
	execSQL(t, s, `UPDATE requirements SET spec = ? WHERE id = 'R-a-1'`, string(spec))
	execSQL(t, s, `UPDATE steps SET acceptance = '["A1","A2"]' WHERE id = 'R-a-1/S2'`)
	_, _ = s.Tick(ctx)
	if len(chk.jobs) != 1 || len(chk.jobs[0].Acceptance) != 1 || chk.jobs[0].Acceptance[0] != (AccCmd{ID: "A1", Command: "test -f a.txt"}) {
		t.Fatalf("legacy check jobs %+v, want exactly A1", chk.jobs)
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
