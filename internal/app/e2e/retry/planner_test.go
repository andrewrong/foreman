package retry

import (
	"context"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// planScript is a planner session that writes plan.json: one build step per
// outcome id it is given, the second depending on the first.
func planScript(ids ...string) scripted.Script {
	steps := ""
	for i, id := range ids {
		dep := ""
		if i > 0 {
			dep = `,"depends_on":["N1"]`
		}
		steps += map[bool]string{true: "", false: ","}[i == 0] + `{"op":"add","temp_id":"N` + string(rune('1'+i)) + `","type":"build","goal":"build ` + id +
			`","acceptance":["` + id + `"],"touches":["root"]` + dep + `}`
	}
	return scripted.Script{Actions: []scripted.Action{
		{Write: &scripted.Write{Path: "$RUN_DIR/plan.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","base_spec_version":1,"steps":[` + steps + `]}`}},
		{Finish: &scripted.Finish{Turns: 2, Input: 200, Output: 40, Text: "planned"}}}}
}

// seedSubmitted submits a size m requirement with no steps, as the owner's
// submit does: hold=replan and a pending planner Run.
func seedSubmitted(t *testing.T, a *app.App, _ clock.Clock) {
	t.Helper()
	req := model.Requirement{ID: ReqID, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1,
		Branch: "foreman/" + ReqID, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeM,
		Spec: model.Spec{Title: "sum", Goal: "Sum adds ints", Change: []string{"sum.go"}, Current: []model.Ref{{Module: "root", Path: "."}},
			Outcome: []model.Acceptance{
				{ID: "A1", EARS: "When Sum(1,2) is called the system shall return 3", Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true},
				{ID: "A2", EARS: "The package shall carry a package comment", Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}}}
	if err := a.Engine.SubmitRequirement(context.Background(), a.Stores.Work, req, nil); err != nil {
		t.Fatal(err)
	}
}

// A size m requirement runs end to end on the planner path: the first plan
// covers only A1 and is refused (PV-2, planner_failed, H04); the second Run's plan
// adds two build steps; they run in order, DT-2 creates the integrate step and
// the pull request is merged. Every model Run has usage, the planner's included.
func TestM1PlannedRequirement(t *testing.T) {
	t.Parallel()
	s := NewScenarioSeeded(t, seedSubmitted)
	s.Q.Push("planner", planScript("A1"))
	s.Q.Push("planner", planScript("A1", "A2"))
	s.Q.Push("coder", CoderCommits("implement Sum", OkFiles()))
	s.Q.Push("coder", CoderFor("document", map[string]string{"doc.go": "// Package sum adds ints.\npackage sum\n"}, "A2"))
	s.Until(80, "pull request merged", func() bool {
		var n int
		Query(s.T, s.App, `SELECT COUNT(*) FROM pull_requests WHERE state = 'merged'`, &n)
		return n == 1
	})

	planners := s.RunsOf("planner")
	if len(planners) != 2 || planners[0].Outcome != "bad_result" || planners[1].Outcome != "ok" || planners[1].Model != "opus" {
		t.Fatalf("planner runs %+v, want a refused plan then an accepted one by opus", planners)
	}
	var builds, integrates, replans, failures, withUsage int
	Query(s.T, s.App, `SELECT COUNT(*) FROM steps WHERE type = 'build' AND state = 'done'`, &builds)
	Query(s.T, s.App, `SELECT COUNT(*) FROM steps WHERE type = 'integrate' AND state = 'done' AND depends_on = '["`+Step1+`","`+Step2+`"]'`, &integrates)
	Query(s.T, s.App, `SELECT COALESCE(json_extract(req_counters, '$.replans'), 0), COALESCE(json_extract(req_counters, '$.planner_failures'), 0) FROM requirements`, &replans, &failures)
	Query(s.T, s.App, `SELECT COUNT(*) FROM runs WHERE role IN ('planner', 'coder', 'reviewer') AND json_extract(usage, '$.turns') > 0`, &withUsage)
	if builds != 2 || integrates != 1 || replans != 1 || failures != 0 || withUsage != 7 || s.Hold() != "none" {
		t.Errorf("%d builds, %d integrate step from DT-2, replans %d, planner_failures %d, %d runs with usage (want 7), hold %s",
			builds, integrates, replans, failures, withUsage, s.Hold())
	}
	if len(s.Gh.Created) != 1 || len(s.Gh.Merges) != 1 {
		t.Errorf("created %d PRs, merges %+v", len(s.Gh.Created), s.Gh.Merges)
	}
}
