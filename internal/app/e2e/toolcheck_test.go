package e2e

import (
	"context"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/toolver"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// TestBlueprintToolCheckYields: with both L0 check slots wanted by two business
// requirements and a requirement of the central version table (its title carries
// toolver.TitleMarker) whose id sorts first, the business checks start and the
// table's waits; it starts once a slot is free (D-540). A running check is never
// interrupted.
func TestBlueprintToolCheckYields(t *testing.T) {
	t.Parallel()
	var queued []func()
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {})
	cfg.SpawnCheck = func(run func()) { queued = append(queued, run) } // a check holds its slot until run
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	ctx := context.Background()
	for id, title := range map[string]string{"R-a1": "Bring mise.toml " + toolver.TitleMarker, "R-m1": "add Sum", "R-m2": "add Sub"} {
		req := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P3, Flow: model.FlowBlueprint,
			SpecVersion: 1, Branch: "foreman/" + id, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
			Spec: model.Spec{Title: title, Goal: "Sum adds two ints", Change: []string{"sum.go"},
				Outcome: []model.Acceptance{{ID: "A1", EARS: "When Sum(1,2) is called the system shall return 3",
					Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}}}
		if err := state.InsertRequirement(ctx, a.Stores.Work, req); err != nil {
			t.Fatal(err)
		}
	}
	checks := func(id string) (n int) {
		Query(t, a, `SELECT count(*) FROM runs WHERE req_id = '`+id+`' AND role = 'check' AND status = 'running'`, &n)
		return
	}
	tick := func() {
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		a.Sched.WaitSessions()
	}
	for i := 0; i < 150 && checks("R-m1")+checks("R-m2")+checks("R-a1") < 2; i++ {
		tick()
	}
	for i := 0; i < 5; i++ { // a few more Ticks: the third check must not slip in
		tick()
	}
	if m1, m2, a1 := checks("R-m1"), checks("R-m2"), checks("R-a1"); m1 != 1 || m2 != 1 || a1 != 0 {
		t.Fatalf("checks started: R-m1 %d, R-m2 %d, tool R-a1 %d, want the business checks to hold the slots and the tool check to wait", m1, m2, a1)
	}
	for _, run := range queued { // the business checks end: the slots are free
		run()
	}
	for i := 0; i < 20 && checks("R-a1") == 0; i++ {
		tick()
	}
	if got := checks("R-a1"); got != 1 {
		t.Errorf("tool check runs = %d once the slots are free, want it to start", got)
	}
}
