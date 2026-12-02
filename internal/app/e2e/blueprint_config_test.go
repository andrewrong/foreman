package e2e

import (
	"context"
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
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {})
	cfg.ScriptFor, cfg.SessionMaxTurns, cfg.Pipeline = q.Pick, 50, p
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a, clk
}

func submitUnflowed(t *testing.T, a *app.App) string {
	req := model.Requirement{ID: ReqID, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1,
		Branch: "foreman/" + ReqID, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "add Sum", Goal: "Sum adds two ints", Change: []string{"sum.go"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When Sum(1,2) is called the system shall return 3",
				Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}}}
	if err := a.Engine.SubmitRequirement(context.Background(), a.Stores.Work, req, nil); err != nil {
		t.Fatal(err)
	}
	var flow string
	Query(t, a, `SELECT flow FROM requirements WHERE id = '`+ReqID+`'`, &flow)
	return flow
}

// TestPipelineDefaultFlowSelectsStateMachine: a submitted requirement that
// names no flow gets pipeline.default_flow; unconfigured (or legacy) it stays
// on the legacy machine, so the blueprint flow is used only when switched on (D-232).
func TestPipelineDefaultFlowSelectsStateMachine(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		p    *schema.Pipeline
		want string
	}{{"unconfigured", nil, "legacy"}, {"legacy", &schema.Pipeline{DefaultFlow: "legacy", SessionResume: true}, "legacy"},
		{"blueprint", &schema.Pipeline{DefaultFlow: "blueprint", SessionResume: true}, "blueprint"}} {
		a, _ := worldPipeline(t, NewScriptQueue(t), c.p)
		if got := submitUnflowed(t, a); got != c.want {
			t.Errorf("%s: flow %q, want %q", c.name, got, c.want)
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
