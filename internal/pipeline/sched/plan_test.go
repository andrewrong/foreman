package sched

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// submitM stores a size-m requirement through the inbox and returns its
// planner Run (created by H01 in the same transaction).
func submitM(t *testing.T, e *inboxEnv, reqID string) runRow {
	t.Helper()
	d := inboxDraft(reqID, "m")
	d["spec"].(map[string]any)["current"] = []any{map[string]any{"module": "calc", "path": "calc"}, map[string]any{"module": "app", "path": "app"}}
	putInbox(t, e.home, reqID+".json", d)
	if _, err := e.s.inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	var r runRow
	e.row(`SELECT id, role, status, COALESCE(model, '') FROM runs WHERE req_id = '`+reqID+`' AND role = 'planner'`, &r.ID, &r.Role, &r.Status, &r.Model)
	return r
}

// The planner is told the whole spec, the trigger text of the run and the
// modules the Spec names, sorted (the values touches may take).
func TestPlanInputIsGatheredFromTheDatabase(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	run := submitM(t, e, "R-p-1")
	req, err := e.s.loadReq(context.Background(), "R-p-1")
	if err != nil {
		t.Fatal(err)
	}
	in, err := e.s.planInput(context.Background(), run, req)
	if err != nil {
		t.Fatal(err)
	}
	if in.RunID != run.ID || in.SpecVersion != 1 || in.Spec.Title != "add Min" || !slices.Equal(in.Modules, []string{"app", "calc"}) || len(in.Steps) != 0 {
		t.Errorf("input %+v", in)
	}
	if len(in.Triggers) != 1 || !strings.Contains(in.Triggers[0], "without steps") {
		t.Errorf("triggers %v, want the submit reason", in.Triggers)
	}
}

// A planner_ok result is applied through table B: the plan's steps exist and
// the hold is gone (H03). A plan the database refuses (here a dependency
// cycle, which only apply_plan_diff sees) leaves nothing behind and counts as a
// failed plan: planner_failures goes up, the hold stays and a new planner Run
// is created (H04).
func TestApplyPlanAppliesOrCountsAFailure(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	ctx := context.Background()
	run := submitM(t, e, "R-p-1")
	step := func(temp string, deps ...string) model.PlanStep {
		return model.PlanStep{Op: "add", TempID: temp, Type: "build", Goal: "g " + temp, Acceptance: []string{"A1"}, Touches: []string{"calc"}, DependsOn: deps}
	}
	cyclic := model.Event{Name: model.EventPlannerOK, Plan: &model.PlanDiff{RunID: run.ID, BaseSpecVersion: 1,
		Steps: []model.PlanStep{step("N1", "N2"), step("N2", "N1")}}}
	if err := e.s.applyPlan(ctx, "R-p-1", cyclic); err != nil {
		t.Fatal(err)
	}
	var n, failures int
	var hold string
	e.row(`SELECT COUNT(*) FROM steps`, &n)
	e.row(`SELECT hold, COALESCE(json_extract(req_counters, '$.planner_failures'), 0) FROM requirements WHERE id = 'R-p-1'`, &hold, &failures)
	if n != 0 || hold != "replan" || failures != 1 {
		t.Fatalf("after a refused plan: %d steps, hold %s, planner_failures %d; want none, replan, 1", n, hold, failures)
	}
	var second string
	e.row(`SELECT id FROM runs WHERE req_id = 'R-p-1' AND role = 'planner' AND id <> '`+run.ID+`'`, &second)
	good := model.Event{Name: model.EventPlannerOK, Plan: &model.PlanDiff{RunID: second, BaseSpecVersion: 1,
		Steps: []model.PlanStep{step("N1"), step("N2", "N1")}}}
	if err := e.s.applyPlan(ctx, "R-p-1", good); err != nil {
		t.Fatal(err)
	}
	var deps string
	e.row(`SELECT hold FROM requirements WHERE id = 'R-p-1'`, &hold)
	e.row(`SELECT COUNT(*) FROM steps WHERE state = 'queued' AND stage = 'code'`, &n)
	e.row(`SELECT depends_on FROM steps WHERE seq = 2`, &deps)
	if hold != "none" || n != 2 || deps != `["R-p-1/S1"]` {
		t.Errorf("after a good plan: hold %s, %d queued steps, S2 depends on %s; want none, 2, S1", hold, n, deps)
	}

	// A result that is not a plan is a failed plan too, with the reason kept.
	submitM(t, e, "R-p-2")
	if err := e.s.applyPlan(ctx, "R-p-2", model.Event{Name: model.EventBadResult, Detail: "plan.json missing"}); err != nil {
		t.Fatal(err)
	}
	e.row(`SELECT COALESCE(json_extract(req_counters, '$.planner_failures'), 0) FROM requirements WHERE id = 'R-p-2'`, &failures)
	if failures != 1 {
		t.Errorf("planner_failures %d after a missing plan, want 1", failures)
	}
}
