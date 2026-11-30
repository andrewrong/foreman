package lifecycle

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// D-138 2: no session is dispatched while a requirement waits for a foreman
// fix: a step-scoped rescuer Run that has not started stays pending until the
// hold is resumed.
func TestRescuerRunWaitsWhileForemanHolds(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	stores, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	eng := state.NewEngine(clk, state.Config{})
	req := model.Requirement{ID: "R-p-1", Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1,
		Branch: "foreman/R-p-1", Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "t", Goal: "g", Change: []string{"c"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "e", Verify: model.VerifyTest, VerifyDetail: "d", SandboxOK: true}}}}
	if err := state.InsertRequirement(ctx, stores.Work, req); err != nil {
		t.Fatal(err)
	}
	for _, st := range []model.StepState{model.StateRunning, model.StateRunning} {
		if err := state.InsertStep(ctx, stores.Work, clk, model.Step{ReqID: req.ID, Type: model.StepBuild, Goal: "g", Acceptance: []string{"A1"},
			Touches: []string{"pipeline"}, State: st, Stage: model.StageCode}); err != nil {
			t.Fatal(err)
		}
	}
	// S1 escalates to a rescuer Run (budget_exceeded goes straight to rescue); S2 reports the defect
	if _, err := eng.Transition(ctx, stores.Work, "R-p-1/S1", state.Event{Name: "budget_exceeded"}); err != nil {
		t.Fatal(err)
	}
	open := func() int {
		runs, err := OpenRescuerRuns(ctx, stores.Work, func(string) bool { return true })
		if err != nil {
			t.Fatal(err)
		}
		return len(runs)
	}
	if n := open(); n != 1 {
		t.Fatalf("%d open rescuer runs before the hold, want 1", n)
	}
	defect := &model.ForemanDefect{Reason: "r", Evidence: "e"}
	if _, err := eng.Transition(ctx, stores.Work, "R-p-1/S2", state.Event{Name: "foreman_defect", Defect: defect}); err != nil {
		t.Fatal(err)
	}
	if n := open(); n != 0 {
		t.Errorf("%d rescuer runs are dispatchable while held, want 0", n)
	}
	if _, err := eng.TransitionReq(ctx, stores.Work, "R-p-1", state.Event{Name: "foreman_resume"}); err != nil {
		t.Fatal(err)
	}
	if n := open(); n != 1 {
		t.Errorf("%d open rescuer runs after the resume, want the pending one back", n)
	}
}
