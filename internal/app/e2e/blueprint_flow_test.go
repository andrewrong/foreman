package e2e

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/pipeline/state"
)

// flowWorld composes the daemon with the blueprint as the default flow (D-233),
// so a requirement submitted without a flow takes it the way a Telegram draft does.
func flowWorld(t *testing.T, q *ScriptQueue) (*Fixture, *app.App, *clock.Fake) {
	t.Helper()
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {})
	cfg.ScriptFor, cfg.SessionMaxTurns = q.Pick, 50
	cfg.Pipeline = &schema.Pipeline{DefaultFlow: "blueprint", SessionResume: true}
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return f, a, clk
}

// trackStates is an afterTick hook that appends the machine state whenever it changes.
func trackStates(t *testing.T, a *app.App, seq *[]string) func() {
	return func() {
		var st string
		Query(t, a, `SELECT COALESCE(json_extract(bp, '$.state'), 'drafted') FROM requirements WHERE id = 'R-m1'`, &st)
		if len(*seq) == 0 || (*seq)[len(*seq)-1] != st {
			*seq = append(*seq, st)
		}
	}
}

// nthRun is the id of the n-th (0-based) run of a role.
func nthRun(t *testing.T, a *app.App, role api.Role, n int) string {
	t.Helper()
	var id string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = '`+string(role)+`' ORDER BY length(id), id LIMIT 1 OFFSET `+string(rune('0'+n)), &id)
	return id
}

func wantAll(t *testing.T, what, text string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(text, w) {
			t.Errorf("%s lacks %q:\n%s", what, w, text)
		}
	}
}

// test:blueprint-flow-intake-to-done (D-250): the whole happy path from the
// owner's approved draft. The submitted requirement takes the blueprint, the
// author writes red tests that the program verifies, the coder gets the plan
// and the tests, then check, review, ci and merge run to done, and each role's
// brief holds what that stage needs.
func TestBlueprintFlowIntakeToDone(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleAuthor, AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst}))
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo}))
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	f, a, clk := flowWorld(t, q)
	if flow := submitUnflowed(t, a); flow != "blueprint" {
		t.Fatalf("submitted draft got flow %q, want blueprint", flow)
	}
	contexts := map[string]string{}
	var seq []string
	driveBlueprint(t, a, clk, 300, "done", collectContexts(f, contexts), trackStates(t, a, &seq))

	var at []string
	for _, st := range seq {
		if slices.Contains([]string{"test_planning", "coding", "checking", "reviewing", "ci_wait", "merging", "done"}, st) {
			at = append(at, st)
		}
	}
	if !slices.Equal(at, []string{"test_planning", "coding", "checking", "reviewing", "ci_wait", "merging", "done"}) {
		t.Errorf("stages passed %v (all states %v)", at, seq)
	}

	author, coder, reviewer := nthRun(t, a, api.RoleAuthor, 0), nthRun(t, a, api.RoleCoder, 0), nthRun(t, a, api.RoleReviewer, 0)
	wantAll(t, "author context", contexts[author], "Sum adds two ints", "Sum(1,2)")
	if Sections(contexts[author])["Test plan"] != "" {
		t.Errorf("the author's own context carries a test plan")
	}
	wantAll(t, "coder Test plan", Sections(contexts[coder])["Test plan"], "A1", "TestSum", "sum_test.go", "Sum(1, 2) returns 3")
	wantAll(t, "reviewer context", contexts[reviewer], "Sum adds two ints")
	if got := Sections(contexts[reviewer])["Test plan"]; got != "" {
		t.Errorf("the reviewer's context carries a test plan:\n%s", got)
	}

	var roles string
	Query(t, a, `SELECT group_concat(role, ' ') FROM (SELECT role FROM runs WHERE req_id = 'R-m1' AND status = 'ended' AND step_id IS NULL ORDER BY length(id), id)`, &roles)
	if !strings.HasPrefix(roles, "author coder check reviewer") {
		t.Errorf("ended runs %q, want author, coder, check, reviewer in that order", roles)
	}
}

// test:blueprint-flow-check-failure-reaches-coder (D-250): from the red tests to
// a failing check. The coder's first try breaks Sum, the program's own `go test`
// output is in the same coder session's Previous failure, and the fix goes to done.
func TestBlueprintFlowCheckFailureReachesCoder(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleAuthor, AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst}))
	q.Push(api.RoleCoder, CoderCommits("first try", map[string]string{"sum.go": "package sum\n\nfunc Sum(a, b int) int { return a - b }\n"}))
	fix := CoderCommits("fix Sum", map[string]string{"sum.go": SumGo})
	fix.NeedResume = true
	q.Push(api.RoleCoder, fix)
	f, a, clk := flowWorld(t, q)
	submitUnflowed(t, a)
	contexts := map[string]string{}
	driveBlueprint(t, a, clk, 300, "done", collectContexts(f, contexts))

	first, second := nthRun(t, a, api.RoleCoder, 0), nthRun(t, a, api.RoleCoder, 1)
	if first == second {
		t.Fatalf("the coder ran once")
	}
	if got := Sections(contexts[first])["Previous failure"]; got != "" {
		t.Errorf("the first coder run already has a Previous failure:\n%s", got)
	}
	wantAll(t, "repair coder's Previous failure", Sections(contexts[second])["Previous failure"], "bad Sum", "sum_test.go")
	// The repair script only runs as a resumed session, so it ran at all only in the first try's session.
	if n := bpField(t, a, "$.session_ids"); n != `["R-m1-s1"]` {
		t.Errorf("session ids %s, want the one coder session", n)
	}
}

// test:blueprint-flow-review-items-reach-same-coder (D-250): from the red tests
// to a review that asks for changes. The reviewer's items are in the same coder
// session's brief, and the requirement reaches done once a review approves.
func TestBlueprintFlowReviewItemsReachSameCoder(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleAuthor, AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst}))
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo}))
	q.Push(api.RoleReviewer, ReviewerSays("changes", "sum.go", 3, "Sum overflows on large inputs", "Sum lacks a doc comment"))
	fix := CoderCommits("document Sum", map[string]string{"sum.go": SumGo + "\n// Sum adds.\n"})
	fix.NeedResume = true
	q.Push(api.RoleCoder, fix)
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	f, a, clk := flowWorld(t, q)
	submitUnflowed(t, a)
	contexts := map[string]string{}
	driveBlueprint(t, a, clk, 300, "done", collectContexts(f, contexts))

	first, second := nthRun(t, a, api.RoleCoder, 0), nthRun(t, a, api.RoleCoder, 1)
	if first == second {
		t.Fatalf("the coder ran once")
	}
	wantAll(t, "repair coder's Open findings", Sections(contexts[second])["Open findings"], "Sum overflows on large inputs", "Sum lacks a doc comment", "sum.go")
	// The repair script only runs as a resumed session, so it ran at all only in the first try's session.
	if n := bpField(t, a, "$.session_ids"); n != `["R-m1-s1"]` {
		t.Errorf("session ids %s, want the one coder session", n)
	}
	var open int
	Query(t, a, `SELECT count(*) FROM findings WHERE req_id = 'R-m1' AND kind = 'review' AND status = 'open'`, &open)
	if open != 0 {
		t.Errorf("%d review findings still open after the approving review", open)
	}
	reviewer2 := nthRun(t, a, api.RoleReviewer, 1)
	if reviewer2 == nthRun(t, a, api.RoleReviewer, 0) {
		t.Errorf("the review ran once")
	}
}
