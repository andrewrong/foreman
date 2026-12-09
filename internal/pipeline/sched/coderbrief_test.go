package sched

import (
	"context"
	"strings"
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

// test:coder-brief-carries-bug (D-358): the coder's brief of a bug requirement
// has spec.bug (observed, expected, repro), which is where the red-base
// requirement puts the failing log its goal points at; a feature has none.
func TestCoderBriefCarriesBug(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	ctx := context.Background()
	brief := func(id, kind string, bug *model.BugInfo) Brief {
		req := model.Requirement{ID: id, Kind: model.Kind(kind), Source: "nightly", Priority: "P0", SpecVersion: 1, Branch: "b", Size: "s", Status: "submitted",
			Spec: model.Spec{Goal: "see bug.observed for the log", Bug: bug, Outcome: []model.Acceptance{{ID: "A1", EARS: "the system shall pass", Verify: model.VerifyCI, VerifyDetail: "test-pg"}}}}
		if err := state.InsertRequirement(ctx, e.s.d.DB, req); err != nil {
			t.Fatal(err)
		}
		if err := state.InsertStep(ctx, e.s.d.DB, e.s.d.Clock, model.Step{ID: id + "/S1", ReqID: id, Type: "build", Goal: "g", Acceptance: []string{"A1"}, State: "running", Stage: "code"}); err != nil {
			t.Fatal(err)
		}
		st, err := e.s.loadStep(ctx, id+"/S1")
		if err != nil {
			t.Fatal(err)
		}
		rq, err := e.s.loadReq(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		b, err := e.s.contextInput(ctx, st, rq, RoleCoder)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	bug := &model.BugInfo{Observed: "Workflow runs failed on base commit abc: ci.\nLog excerpt:\ninitdb: shmget: No space left on device", Expected: "green",
		Repro: []string{"open the failing run"}, CauseStatus: model.CauseSuspected}
	b := brief("R-b-1", "bug", bug)
	if b.Bug == nil || !strings.Contains(b.Bug.Observed, "initdb: shmget: No space left on device") || b.Bug.Expected != "green" || len(b.Bug.Repro) != 1 {
		t.Errorf("bug brief Bug = %+v", b.Bug)
	}
	if f := brief("R-b-2", "feature", nil); f.Bug != nil {
		t.Errorf("feature brief Bug = %+v", f.Bug)
	}
}
