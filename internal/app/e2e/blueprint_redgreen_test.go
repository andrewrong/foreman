package e2e

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// test:blueprint-red-green-gate-reaches-coder (D-282): from the coder's commits to the
// gate's verdict. The first try commits test and code together; the program's check
// names that commit in the coder's Previous failure, and the repair, which splits the
// history into a test commit (red) and a code commit, reaches done with the table in
// the pull request body.
func TestBlueprintRedGreenGateReachesCoder(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	mixed := []scripted.Action{
		{Write: &scripted.Write{Path: "sum.go", Content: SumGo}},
		{Write: &scripted.Write{Path: "sum_test.go", Content: SumTst}},
		{Git: []string{"add", "-A"}}, {Git: []string{"commit", "-q", "-m", "Sum with its test"}},
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: CoderOkResult}},
		{Finish: &scripted.Finish{Turns: 2, Input: 100, Output: 20, Text: "done"}},
	}
	q.Push(api.RoleCoder, scripted.Script{Actions: mixed})
	split := scripted.Script{NeedResume: true, Actions: []scripted.Action{
		{Git: []string{"reset", "-q", "--mixed", "HEAD~1"}},
		{Git: []string{"add", "sum_test.go"}}, {Git: []string{"commit", "-q", "-m", "test: Sum"}},
		{Git: []string{"add", "sum.go"}}, {Git: []string{"commit", "-q", "-m", "Sum"}},
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: CoderOkResult}},
		{Finish: &scripted.Finish{Turns: 2, Input: 100, Output: 20, Text: "done"}},
	}}
	q.Push(api.RoleCoder, split)
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	f, a, clk, gh := flowWorldGh(t, q)
	submitUnflowed(t, a)
	contexts := map[string]string{}
	driveBlueprint(t, a, clk, 300, "done", collectContexts(f, contexts))

	second := nthRun(t, a, api.RoleCoder, 1)
	wantAll(t, "repair coder's Previous failure", Sections(contexts[second])["Previous failure"],
		"red-green history", "Sum with its test", "sum.go", "test files only")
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
