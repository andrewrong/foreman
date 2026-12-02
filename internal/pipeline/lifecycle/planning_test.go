package lifecycle

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// env is the planning store over real stores, with the inbox of package lifecycle
// to put size-m requirements in.
type env struct {
	t    *testing.T
	st   Planning
	in   *Drafts
	home string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	stores, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	home, eng := t.TempDir(), state.NewEngine(clk, state.Config{})
	in := New(Deps{DB: stores.Work, Engine: eng, Clock: clk, Home: home,
		Names:   func() []string { return []string{"p"} },
		Resolve: func(id string) (string, bool) { return "p", model.ProjectOf(id) == "p" }})
	return &env{t: t, st: Planning{DB: stores.Work, Engine: eng, Constitution: "c"}, in: in, home: home}
}

func (e *env) row(q string, dst ...any) {
	e.t.Helper()
	err := e.st.DB.Read(context.Background(), func(tx *sql.Tx) error { return tx.QueryRow(q).Scan(dst...) })
	if err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
}

// submitM stores a size-m requirement through the inbox, replans it and
// returns its planner Run (created by H01) and its spec.
func submitM(t *testing.T, e *env, reqID string) (PlannerRun, model.Spec) {
	t.Helper()
	doc := map[string]any{"schema_version": 1, "req_id": reqID, "size": "m", "ready": true, "kind": "behavior", "layers": []string{"compute"}, "est_lines": 100,
		"spec": map[string]any{"title": "add Min", "goal": "Package calc gains Min.",
			"current": []any{map[string]any{"module": "calc", "path": "calc"}, map[string]any{"module": "app", "path": "app"}},
			"change":  []any{"calc/calc.go"},
			"outcome": []any{map[string]any{"id": "A1", "ears": "当调用 Min(2, 3) 时，系统应当返回 2",
				"verify": "test", "verify_detail": "go test ./calc/... runs TestMin", "sandbox_ok": true}}}}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	dir := InboxDir(e.home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, reqID+".json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.in.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	// D-220: the submit leaves one step and no planner. These tests exercise the
	// planner path, so drop that step and replan (what a failed step's rescue
	// or replan choice fires), which is what creates the planner Run.
	if err := e.st.DB.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM steps WHERE req_id = ?`, reqID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.Engine.TransitionReq(context.Background(), e.st.DB, reqID, state.Event{Name: "replan_trigger", Detail: "submitted without steps (m)"}); err != nil {
		t.Fatal(err)
	}
	runs, err := e.st.OpenRuns(context.Background(), func(id string) bool { return id == reqID })
	if err != nil || len(runs) != 1 {
		t.Fatalf("planner runs of %s: %v, %v", reqID, runs, err)
	}
	var spec string
	e.row(`SELECT spec FROM requirements WHERE id = '`+reqID+`'`, &spec)
	var sp model.Spec
	if err := json.Unmarshal([]byte(spec), &sp); err != nil {
		t.Fatal(err)
	}
	return runs[0], sp
}

// The planner is told the whole spec, the trigger text of the run and the
// modules the Spec names, sorted (the values touches may take).
func TestPlanInputIsGatheredFromTheDatabase(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	run, spec := submitM(t, e, "R-p-1")
	in, err := e.st.Input(context.Background(), run.ID, "R-p-1", spec)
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
	e := newEnv(t)
	ctx := context.Background()
	run, _ := submitM(t, e, "R-p-1")
	step := func(temp string, deps ...string) model.PlanStep {
		return model.PlanStep{Op: "add", TempID: temp, Type: "build", Goal: "g " + temp, Acceptance: []string{"A1"}, Touches: []string{"calc"}, DependsOn: deps}
	}
	cyclic := model.Event{Name: model.EventPlannerOK, Plan: &model.PlanDiff{RunID: run.ID, BaseSpecVersion: 1,
		Steps: []model.PlanStep{step("N1", "N2"), step("N2", "N1")}}}
	if err := e.st.Apply(ctx, "R-p-1", cyclic); err != nil {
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
	if err := e.st.Apply(ctx, "R-p-1", good); err != nil {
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
	if err := e.st.Apply(ctx, "R-p-2", model.Event{Name: model.EventBadResult, Detail: "plan.json missing"}); err != nil {
		t.Fatal(err)
	}
	e.row(`SELECT COALESCE(json_extract(req_counters, '$.planner_failures'), 0) FROM requirements WHERE id = 'R-p-2'`, &failures)
	if failures != 1 {
		t.Errorf("planner_failures %d after a missing plan, want 1", failures)
	}
}
