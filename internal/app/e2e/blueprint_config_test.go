package e2e

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

func worldPipeline(t *testing.T, q *ScriptQueue, p *schema.Pipeline) (*app.App, *clock.Fake) {
	cfg, clk := pipelineConfig(t, q, p)
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a, clk
}

func pipelineConfig(t *testing.T, q *ScriptQueue, p *schema.Pipeline) (app.Config, *clock.Fake) {
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {})
	cfg.ScriptFor, cfg.SessionMaxTurns, cfg.Pipeline = q.Pick, 50, p
	return cfg, clk
}

func submitUnflowed(t *testing.T, a *app.App) string {
	req := model.Requirement{ID: ReqID, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1,
		Branch: "foreman/" + ReqID, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "add Sum", Goal: "Sum adds two ints", Change: []string{"sum.go"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When Sum(1,2) is called the system shall return 3",
				Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}}}
	if err := a.Engine.SubmitRequirement(context.Background(), a.Stores.Work, req, nil); err != nil {
		if errors.Is(err, state.ErrLegacyFlow) {
			return "refused"
		}
		t.Fatal(err)
	}
	var flow string
	Query(t, a, `SELECT flow FROM requirements WHERE id = '`+ReqID+`'`, &flow)
	return flow
}

// TestPipelineDefaultFlowSelectsStateMachine: a submitted requirement that
// names no flow gets pipeline.default_flow, which is blueprint by default; a
// legacy default is refused when the requirement is created (D-260).
func TestPipelineDefaultFlowSelectsStateMachine(t *testing.T) {
	t.Parallel()
	dp := schema.DefaultRuntime().Pipeline
	for _, c := range []struct {
		name string
		p    *schema.Pipeline
		want string
	}{{"defaults", &dp, "blueprint"}, {"legacy", &schema.Pipeline{DefaultFlow: "legacy", SessionResume: true}, "refused"},
		{"blueprint", &schema.Pipeline{DefaultFlow: "blueprint", SessionResume: true}, "blueprint"}} {
		a, _ := worldPipeline(t, NewScriptQueue(t), c.p)
		if got := submitUnflowed(t, a); got != c.want {
			t.Errorf("%s: flow %q, want %q", c.name, got, c.want)
		}
	}
}

// TestStartupRefusesLiveLegacyRequirement: the daemon refuses to start while
// a legacy requirement is not terminal, and starts with only finished ones
// (D-260).
func TestStartupRefusesLiveLegacyRequirement(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name     string
		stepSt   model.StepState
		wantFail bool
	}{{"live step", model.StateQueued, true}, {"finished", model.StateDone, false}} {
		cfg, _ := pipelineConfig(t, NewScriptQueue(t), &schema.Pipeline{DefaultFlow: "blueprint", SessionResume: true})
		cfg.SkipLegacyGuard = false
		a, err := app.Compose(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		req := model.Requirement{ID: ReqID, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1,
			Branch: "foreman/" + ReqID, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
			Spec: model.Spec{Title: "t", Goal: "g", Change: []string{"c"}, Outcome: []model.Acceptance{{ID: "A1", EARS: "e", Verify: model.VerifyTest, VerifyDetail: "d", SandboxOK: true}}}}
		if err := state.InsertRequirement(context.Background(), a.Stores.Work, req); err != nil {
			t.Fatal(err)
		}
		step := model.Step{ReqID: ReqID, Type: model.StepBuild, Goal: "g", Acceptance: []string{"A1"}, Touches: []string{"root"}, State: c.stepSt, Stage: model.StageCode}
		if err := state.InsertStep(context.Background(), a.Stores.Work, cfg.Clock, step); err != nil {
			t.Fatal(err)
		}
		a.Close()
		b, err := app.Compose(context.Background(), cfg)
		if c.wantFail != (err != nil) {
			t.Errorf("%s: Compose err = %v, want failure %v", c.name, err, c.wantFail)
		}
		if err != nil && !strings.Contains(err.Error(), "legacy") {
			t.Errorf("%s: error does not say legacy: %v", c.name, err)
		}
		if b != nil {
			b.Close()
		}
	}
}

// TestPipelineSessionResumeOffStartsFresh: with pipeline.session_resume false
// no transcript is kept, so the continuation after max_turns is a fresh
// session (the scripted harness refuses --resume for it) and still finishes.
func TestPipelineSessionResumeOffStartsFresh(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, outOfTurns(60))
	fresh := CoderCommits("implement Sum", OkFiles())
	fresh.NeedFresh = true
	q.Push(api.RoleCoder, fresh)
	a, clk := worldPipeline(t, q, &schema.Pipeline{DefaultFlow: "blueprint", SessionResume: false})
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 400, "done")
	if bad := bpField(t, a, "$.counters.bad_result"); bad != "" && bad != "0" {
		t.Errorf("bad_result count %s", bad)
	}
}

// TestBlueprintSubmitRunsOnlyTheStateMachine: a requirement submitted through
// the engine's own entry point with default_flow=blueprint reaches merged with
// exactly one coder run and no planner or step, so no legacy phase drives the
// same requirement beside the state machine (D-233).
func TestBlueprintSubmitRunsOnlyTheStateMachine(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	a, clk := worldPipeline(t, q, &schema.Pipeline{DefaultFlow: "blueprint", SessionResume: true})
	if flow := submitUnflowed(t, a); flow != "blueprint" {
		t.Fatalf("flow %q", flow)
	}
	driveBlueprint(t, a, clk, 200, "done")
	var coders, planners, steps int
	Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-m1' AND role = 'coder'`, &coders)
	Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-m1' AND role = 'planner'`, &planners)
	Query(t, a, `SELECT count(*) FROM steps WHERE req_id = 'R-m1'`, &steps)
	if coders != 1 || planners != 0 || steps != 0 {
		t.Errorf("coder runs %d planner runs %d steps %d, want 1 0 0", coders, planners, steps)
	}
}

// TestBlueprintOwnerIntakeTakesDefaultFlow: a draft opened by the owner's chat
// intake (Telegram, which stores it without naming a flow) gets
// pipeline.default_flow at its first insert, and the later submit keeps it (D-233).
func TestBlueprintOwnerIntakeTakesDefaultFlow(t *testing.T) {
	t.Parallel()
	a, _ := worldPipeline(t, NewScriptQueue(t), &schema.Pipeline{DefaultFlow: "blueprint", SessionResume: true})
	id, err := a.Sched.Drafts().IntakeNew(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	var flow string
	Query(t, a, `SELECT flow FROM requirements WHERE id = '`+id+`'`, &flow)
	if flow != "blueprint" {
		t.Fatalf("flow %q, want blueprint", flow)
	}
	req := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1,
		Branch: "foreman/" + id, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "t", Goal: "g", Change: []string{"a.go"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When x the system shall y", Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}}}
	if err := a.Engine.SubmitRequirement(context.Background(), a.Stores.Work, req, nil); err != nil {
		t.Fatal(err)
	}
	var steps, runs int
	Query(t, a, `SELECT flow FROM requirements WHERE id = '`+id+`'`, &flow)
	Query(t, a, `SELECT count(*) FROM steps WHERE req_id = '`+id+`'`, &steps)
	Query(t, a, `SELECT count(*) FROM runs WHERE req_id = '`+id+`'`, &runs)
	if flow != "blueprint" || steps != 0 || runs != 0 {
		t.Errorf("after submit: flow %s steps %d runs %d", flow, steps, runs)
	}
}

// TestBlueprintTickIsolatesBrokenRequirement: a requirement whose machine row
// cannot be read does not stop the requirements after it (D-233); Tick still
// reports its error.
func TestBlueprintTickIsolatesBrokenRequirement(t *testing.T) {
	t.Parallel()
	_, a, clk := blueprintWorld(t)
	insertBlueprintReq(t, a)
	broken := model.Requirement{ID: "R-a0", Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/R-a0", Hold: model.HoldNone, Status: model.StatusDraft, Size: model.SizeS, Spec: model.Spec{Title: "b", Goal: "b"}}
	if err := state.InsertRequirement(context.Background(), a.Stores.Work, broken); err != nil {
		t.Fatal(err)
	}
	sqlExec(t, a, `UPDATE requirements SET bp = '{"state":"drafted","cost_cap":"x"}' WHERE id = 'R-a0'`)
	var tickErr error
	var st string
	for i := 0; i < 200 && st != "done"; i++ {
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(context.Background()); err != nil {
			tickErr = err
		}
		a.Sched.WaitSessions()
		Query(t, a, `SELECT COALESCE(json_extract(bp, '$.state'), 'drafted') FROM requirements WHERE id = 'R-m1'`, &st)
	}
	if st != "done" {
		t.Fatalf("R-m1 stopped in %q behind a broken requirement", st)
	}
	if tickErr == nil {
		t.Error("the broken requirement's error was swallowed")
	}
}
