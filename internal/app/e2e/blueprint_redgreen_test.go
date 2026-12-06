package e2e

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// test:blueprint-red-green-gate-reaches-coder (D-282, D-300): from the coder's commits
// to the reviewer's context. The coder commits test and code together, so the history
// does not prove red-then-green; the check still passes (the proof is advisory), the
// reviewer's context carries the warning and the coder's No-Red reason, and the
// requirement reaches done with the coverage table in the pull request body.
func TestBlueprintRedGreenGateReachesCoder(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	mixed := []scripted.Action{
		{Write: &scripted.Write{Path: "sum.go", Content: SumGo}},
		{Write: &scripted.Write{Path: "sum_test.go", Content: SumTst}},
		{Git: []string{"add", "-A"}}, {Git: []string{"commit", "-q", "-m", "Sum with its test", "-m", "No-Red: Sum and its test were written as one unit"}},
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: CoderOkResult}},
		{Finish: &scripted.Finish{Turns: 2, Input: 100, Output: 20, Text: "done"}},
	}
	q.Push(api.RoleCoder, scripted.Script{Actions: mixed})
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	f, a, clk, gh := flowWorldGh(t, q)
	submitUnflowed(t, a)
	contexts := map[string]string{}
	driveBlueprint(t, a, clk, 300, "done", collectContexts(f, contexts))

	if n, _ := coderRuns(t, a); n != 1 {
		t.Errorf("coder runs = %d; an unproven red-green history must not send the coder back", n)
	}
	review := nthRun(t, a, api.RoleReviewer, 0)
	wantAll(t, "reviewer's Red-green not proven", Sections(contexts[review])["Red-green not proven"],
		"red-green not proven: ", "Sum with its test", "test files only", "No-Red", "Sum and its test were written as one unit", "advisory")
	var bodies string
	gh.Mu.Lock()
	defer gh.Mu.Unlock()
	for _, pr := range gh.Created {
		bodies += pr.Body
	}
	if !strings.Contains(bodies, "A1") || !strings.Contains(bodies, "TestSum") {
		t.Errorf("pull request body has no coverage table for A1/TestSum: %q", bodies)
	}
}
