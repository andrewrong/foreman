package e2e

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/pipeline/state"
)

// test:blueprint-plan-stage-runs-author (D-247): a requirement whose plan is
// pending runs the author first, in its own session; the program checks the
// head (only tests, red for the right reason) and only then does the coder run.
func TestBlueprintPlanStageRunsAuthor(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleAuthor, AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst}))
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo}))
	_, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 200, "done")
	var roles string
	Query(t, a, `SELECT group_concat(role, ' ') FROM (SELECT role FROM runs WHERE req_id = 'R-m1' AND status = 'ended' AND step_id IS NULL ORDER BY length(id), id)`, &roles)
	if !strings.HasPrefix(roles, "author coder check") {
		t.Errorf("ended runs %q, want the author before the coder", roles)
	}
	if got := bpField(t, a, "$.plan"); got != "done" {
		t.Errorf("plan = %q after the stage, want done", got)
	}
	if bpField(t, a, "$.author_session") == "" {
		t.Errorf("no author session recorded")
	}
}

// test:blueprint-coder-gets-test-plan (D-247): from the first draft to what the
// coder receives. The author's plan (items, test names, files, assertions) is
// in the coder's context.md although the author's run directory is long gone,
// and the tests themselves are on the branch the coder works on.
func TestBlueprintCoderGetsTestPlan(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleAuthor, AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst}))
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo}))
	f, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	contexts := map[string]string{}
	driveBlueprint(t, a, clk, 200, "done", collectContexts(f, contexts))

	var coder string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id), id LIMIT 1`, &coder)
	plan := Sections(contexts[coder])["Test plan"]
	for _, want := range []string{"A1", "TestSum", "sum_test.go", "Sum(1, 2) returns 3"} {
		if !strings.Contains(plan, want) {
			t.Errorf("coder's Test plan lacks %q:\n%s", want, plan)
		}
	}
	var author string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'author' ORDER BY length(id), id LIMIT 1`, &author)
	if Sections(contexts[author])["Test plan"] != "" {
		t.Errorf("the author's own context carries a test plan")
	}
}

// test:blueprint-plan-feedback-same-session (D-247): a head the gate refuses
// goes back to the same author session with the gate's words in its brief, and
// the finding closes once the plan passes.
func TestBlueprintPlanFeedbackSameSession(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleAuthor, AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst, "notes.md": "stray\n"}))
	fix := AuthorCommits("remove the stray file", nil)
	fix.Actions = append([]scripted.Action{{Git: []string{"rm", "-q", "-f", "notes.md"}}}, fix.Actions...)
	fix.NeedFresh = true // D-278: a retry is a new session, the gate finding is in its brief
	q.Push(api.RoleAuthor, fix)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo}))
	f, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	contexts := map[string]string{}
	driveBlueprint(t, a, clk, 200, "done", collectContexts(f, contexts))

	var second string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'author' ORDER BY length(id) DESC, id DESC LIMIT 1`, &second)
	prev := Sections(contexts[second])["Previous failure"]
	for _, want := range []string{"only test files", "notes.md"} {
		if !strings.Contains(prev, want) {
			t.Errorf("second author's Previous failure lacks %q:\n%s", want, prev)
		}
	}
	var status string
	Query(t, a, `SELECT status FROM findings WHERE req_id = 'R-m1' AND scope = 'R-m1/P1'`, &status)
	if status != "closed" {
		t.Errorf("plan finding %q after the plan passed, want closed", status)
	}
}

// test:blueprint-plan-over-cap-asks-owner (D-247): an author that cannot get
// the plan past the gate in two rounds hands the requirement off, and the ask
// the owner gets carries the gate's reason, not a generic text.
func TestBlueprintPlanOverCapAsksOwner(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	for i := range 3 {
		round := strings.Repeat("// round\n", i) // every round commits something new
		s := AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst + round, "sum.go": SumGo + round})
		s.NeedFresh = i > 0 // D-278: later rounds start a new author session
		q.Push(api.RoleAuthor, s)
	}
	_, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 200, "handed_off")
	var text string
	Query(t, a, `SELECT message FROM notify_queue WHERE req_id = 'R-m1' AND kind = 'handoff'`, &text)
	if !strings.Contains(text, "sum.go") || !strings.Contains(text, "test files") {
		t.Errorf("hand-off message lacks the gate's reason:\n%s", text)
	}
}

// test:blueprint-plan-retry-reenters-plan (D-247): the owner's retry of a plan
// stage hand-off goes back to the same author session, not to the coder, and
// the plan that then passes the gate lets the requirement reach done.
func TestBlueprintPlanRetryReentersPlan(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	for i := range 3 {
		round := strings.Repeat("// round\n", i)
		s := AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst + round, "sum.go": SumGo + round})
		s.NeedFresh = i > 0
		q.Push(api.RoleAuthor, s)
	}
	fix := AuthorCommits("tests only", map[string]string{"sum_test.go": SumTst + "// fixed\n"})
	fix.Actions = append([]scripted.Action{{Git: []string{"rm", "-q", "-f", "sum.go"}}}, fix.Actions...)
	fix.NeedFresh = true
	q.Push(api.RoleAuthor, fix)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo}))
	_, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 200, "handed_off")
	if q.Launches(api.RoleCoder) != 0 {
		t.Fatalf("%d coder launches before the retry, want 0", q.Launches(api.RoleCoder))
	}
	ctx := context.Background()
	var id string
	Query(t, a, `SELECT id FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &id)
	an := ask.Answerer{Store: ask.Store{DB: a.Stores.Work}, Deliver: func(ctx context.Context, req, askID, opt string) error {
		return a.Sched.Drafts().Blueprint().OwnerAnswer(ctx, req, askID, opt)
	}}
	if res, err := an.Answer(ctx, id, "retry"); err != nil || res.Stale {
		t.Fatalf("tap: %+v, %v", res, err)
	}
	if got := bpField(t, a, "$.next_session"); got != "plan" {
		t.Errorf("next_session %q after the retry, want plan", got)
	}
	driveBlueprint(t, a, clk, 200, "done")
	if q.Launches(api.RoleAuthor) != 4 {
		t.Errorf("%d author launches, want 4 (the retry re-entered the plan stage)", q.Launches(api.RoleAuthor))
	}
}

// test:blueprint-author-run-records-usage: the author run that ends ok (the
// plan gate passes) keeps the session's tokens and cost on its runs row and in
// the requirement's per-role cost, as the coder's does; the gate's verdict is
// the event, the usage is the session's.
func TestBlueprintAuthorRunRecordsUsage(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	author := AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst})
	author.Actions[len(author.Actions)-1] = scripted.Action{Finish: &scripted.Finish{Turns: 2, Input: 123, Output: 45, CostUSD: 0.75, Text: "done"}}
	q.Push(api.RoleAuthor, author)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo}))
	_, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 200, "done")
	var in, out int64
	var cost float64
	Query(t, a, `SELECT COALESCE(json_extract(usage, '$.input_tokens'), -1), COALESCE(json_extract(usage, '$.output_tokens'), -1), COALESCE(json_extract(usage, '$.cost_usd'), -1)
		FROM runs WHERE req_id = 'R-m1' AND role = 'author' AND status = 'ended' ORDER BY length(id), id LIMIT 1`, &in, &out, &cost)
	if in != 123 || out != 45 || cost != 0.75 {
		t.Errorf("author run usage in=%d out=%d cost=%v, want 123/45/0.75", in, out, cost)
	}
	var byRole float64
	Query(t, a, `SELECT COALESCE(json_extract(bp, '$.cost_by_role.author'), -1) FROM requirements WHERE id = 'R-m1'`, &byRole)
	if byRole != 0.75 {
		t.Errorf("requirement cost of the author = %v, want 0.75", byRole)
	}
}

// test:blueprint-author-context-has-test-command-and-rules (D-279): from the
// first draft to what the author receives. With a project test command and
// context files configured, the author run's context.md names that command and
// carries the project rules, like the coder's.
func TestBlueprintAuthorContextHasTestCommandAndRules(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleAuthor, AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst}))
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo}))
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {})
	cfg.ScriptFor = q.Pick
	cfg.CoderContextFiles = []string{"go.mod"}
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	insertBlueprintReq(t, a)
	contexts := map[string]string{}
	driveBlueprint(t, a, clk, 200, "done", collectContexts(f, contexts))

	var author string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'author' ORDER BY length(id), id LIMIT 1`, &author)
	secs := Sections(contexts[author])
	if got := secs["Project test command"]; !strings.Contains(got, "test -count=1 ./...") {
		t.Errorf("author's Project test command section lacks the L0 command:\n%s", got)
	}
	if got := secs["Project rules — read before creating packages or adding imports"]; !strings.Contains(got, "module ") {
		t.Errorf("author's project rules lack the context file:\n%s", got)
	}
}

// test:blueprint-plan-fail-retry-fresh-session (D-278): a head the gate refuses
// starts a NEW author session (the scripted harness fails a run that resumes
// when it needs a fresh one); the gate's words are in the new session's brief,
// and the author's session id changes with every start.
func TestBlueprintPlanFailRetryFreshSession(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleAuthor, AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst, "notes.md": "stray\n"}))
	fix := AuthorCommits("remove the stray file", nil)
	fix.Actions = append([]scripted.Action{{Git: []string{"rm", "-q", "-f", "notes.md"}}}, fix.Actions...)
	fix.NeedFresh = true
	q.Push(api.RoleAuthor, fix)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo}))
	f, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	contexts := map[string]string{}
	driveBlueprint(t, a, clk, 200, "done", collectContexts(f, contexts))

	if got := bpField(t, a, "$.author_session"); got != "R-m1-a2" {
		t.Errorf("author session %q after one retry, want the new R-m1-a2", got)
	}
	var second string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'author' ORDER BY length(id) DESC, id DESC LIMIT 1`, &second)
	prev := Sections(contexts[second])["Previous failure"]
	for _, want := range []string{"only test files", "notes.md"} {
		if !strings.Contains(prev, want) {
			t.Errorf("fresh author's Previous failure lacks %q:\n%s", want, prev)
		}
	}
}

// test:blueprint-plan-max-turns-resumes-author (D-278): an author that ran out
// of turns without a result is continued in the same session (the scripted
// harness fails a run that is not a real resume), and it costs a plan round,
// not a bad result.
func TestBlueprintPlanMaxTurnsResumesAuthor(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleAuthor, outOfTurns(60))
	q.Push(api.RoleAuthor, resumed(AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst})))
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo}))
	_, a, clk, _ := worldWith(t, q, 50)
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 200, "done")
	if got := bpField(t, a, "$.author_session"); got != "R-m1-a1" {
		t.Errorf("author session %q, want the same R-m1-a1 after max turns", got)
	}
	if q.Launches(api.RoleAuthor) != 2 {
		t.Errorf("%d author launches, want 2", q.Launches(api.RoleAuthor))
	}
}
