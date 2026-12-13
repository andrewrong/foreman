package bpsession

import (
	"slices"
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
)

// test:blueprint-flow-intake-to-done (D-250): the whole happy path from the
// owner's approved draft. The submitted requirement takes the blueprint, the
// coder writes its tests red-green and the program verifies the history
// (D-282), then check, review, ci and merge run to done, and each role's brief
// holds what that stage needs.
func TestBlueprintFlowIntakeToDone(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	f, a, clk := FlowWorld(t, q)
	if flow := SubmitUnflowed(t, a); flow != "blueprint" {
		t.Fatalf("submitted draft got flow %q, want blueprint", flow)
	}
	contexts := map[string]string{}
	var seq []string
	DriveBlueprint(t, a, clk, 300, "done", CollectContexts(f, contexts), TrackStates(t, a, &seq))

	var at []string
	for _, st := range seq {
		if slices.Contains([]string{"coding", "checking", "reviewing", "ci_wait", "merging", "done"}, st) {
			at = append(at, st)
		}
	}
	if !slices.Equal(at, []string{"coding", "checking", "reviewing", "ci_wait", "merging", "done"}) {
		t.Errorf("stages passed %v (all states %v)", at, seq)
	}

	coder, reviewer := NthRun(t, a, api.RoleCoder, 0), NthRun(t, a, api.RoleReviewer, 0)
	WantAll(t, "coder context", contexts[coder], "Sum adds two ints", "Sum(1,2)")
	WantAll(t, "reviewer context", contexts[reviewer], "Sum adds two ints")

	var roles string
	Query(t, a, `SELECT group_concat(role, ' ') FROM (SELECT role FROM runs WHERE req_id = 'R-m1' AND status = 'ended' AND step_id IS NULL ORDER BY length(id), id)`, &roles)
	if !strings.HasPrefix(roles, "coder check reviewer") {
		t.Errorf("ended runs %q, want coder, check, reviewer in that order", roles)
	}
}

// test:blueprint-flow-check-failure-reaches-coder (D-250): from the coder's red-green tests to
// a failing check. The coder's first try breaks Sum, the program's own `go test`
// output is in the same coder session's Previous failure, and the fix goes to done.
func TestBlueprintFlowCheckFailureReachesCoder(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("first try", map[string]string{"sum_test.go": SumTst, "sum.go": "package sum\n\nfunc Sum(a, b int) int { return a - b }\n"}))
	fix := CoderCommits("fix Sum", map[string]string{"sum.go": SumGo})
	fix.NeedFresh = true // every repair round starts a new session (D-301)
	q.Push(api.RoleCoder, fix)
	f, a, clk := FlowWorld(t, q)
	SubmitUnflowed(t, a)
	contexts := map[string]string{}
	DriveBlueprint(t, a, clk, 300, "done", CollectContexts(f, contexts))

	first, second := NthRun(t, a, api.RoleCoder, 0), NthRun(t, a, api.RoleCoder, 1)
	if first == second {
		t.Fatalf("the coder ran once")
	}
	if got := Sections(contexts[first])["Previous failure"]; got != "" {
		t.Errorf("the first coder run already has a Previous failure:\n%s", got)
	}
	WantAll(t, "repair coder's Previous failure", Sections(contexts[second])["Previous failure"], "bad Sum", "sum_test.go")
	// The repair script only runs as a fresh session (D-301): the round has its own session id.
	if n := BpField(t, a, "$.session_ids"); n != `["R-m1-s1","R-m1-s2"]` {
		t.Errorf("session ids %s, want the first session and one repair session", n)
	}
}

// test:blueprint-flow-review-items-reach-same-coder (D-250): from the coder's tests
// to a review that asks for changes. The reviewer's items are in the same coder
// session's brief, and the requirement reaches done once a review approves.
func TestBlueprintFlowReviewItemsReachSameCoder(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	q.Push(api.RoleReviewer, ReviewerSays("changes", "sum.go", 3, "Sum overflows on large inputs", "Sum lacks a doc comment"))
	fix := CoderCommits("document Sum", map[string]string{"sum.go": SumGo + "\n// Sum adds.\n"})
	fix.NeedFresh = true // every repair round starts a new session (D-301)
	q.Push(api.RoleCoder, fix)
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	f, a, clk := FlowWorld(t, q)
	SubmitUnflowed(t, a)
	contexts := map[string]string{}
	DriveBlueprint(t, a, clk, 300, "done", CollectContexts(f, contexts))

	first, second := NthRun(t, a, api.RoleCoder, 0), NthRun(t, a, api.RoleCoder, 1)
	if first == second {
		t.Fatalf("the coder ran once")
	}
	WantAll(t, "repair coder's Open findings", Sections(contexts[second])["Open findings"], "Sum overflows on large inputs", "Sum lacks a doc comment", "sum.go")
	// The repair script only runs as a fresh session (D-301): the round has its own session id.
	if n := BpField(t, a, "$.session_ids"); n != `["R-m1-s1","R-m1-s2"]` {
		t.Errorf("session ids %s, want the first session and one repair session", n)
	}
	var open int
	Query(t, a, `SELECT count(*) FROM findings WHERE req_id = 'R-m1' AND kind = 'review' AND status = 'open'`, &open)
	if open != 0 {
		t.Errorf("%d review findings still open after the approving review", open)
	}
	reviewer2 := NthRun(t, a, api.RoleReviewer, 1)
	if reviewer2 == NthRun(t, a, api.RoleReviewer, 0) {
		t.Errorf("the review ran once")
	}
}
