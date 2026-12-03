package e2e

import (
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
)

// test:blueprint-bad-result-text-reaches-coder (D-248, B21): a result the
// program rejects (failed L0 command, no waiver) goes back to the same coder
// session, and its brief lists the validator's words under "Open findings",
// not a reviewer's verdict.
func TestBlueprintBadResultTextReachesCoder(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	acts := []scripted.Action{
		{Write: &scripted.Write{Path: "sum.go", Content: SumGo}},
		{Write: &scripted.Write{Path: "sum_test.go", Content: SumTst}},
		{Git: []string{"add", "-A"}},
		{Git: []string{"commit", "-q", "-m", "implement Sum"}},
		{Write: &scripted.Write{Path: "$RUN_DIR/l0-check.state", Content: `{"pass":false,"failed":["go vet"]}`}},
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"coder","status":"ok","commits":["{{HEAD}}"],` +
			`"acceptance":[{"id":"A1","result":"pass","evidence":"go test"}]}`}},
		{Finish: &scripted.Finish{Turns: 2, Input: 10, Output: 2, Text: "done"}},
	}
	q.Push(api.RoleCoder, scripted.Script{Actions: acts})
	fix := CoderCommits("fix vet", map[string]string{"notes.txt": "vet fixed\n"})
	fix.NeedResume = true
	q.Push(api.RoleCoder, fix)
	f, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	contexts := map[string]string{}
	driveBlueprint(t, a, clk, 200, "done", collectContexts(f, contexts))
	if q.Launches(api.RoleCoder) != 2 {
		t.Fatalf("%d coder launches, want 2", q.Launches(api.RoleCoder))
	}
	var last string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id) DESC, id DESC LIMIT 1`, &last)
	open := Sections(contexts[last])["Open findings"]
	if !strings.Contains(open, "go vet") {
		t.Errorf("second coder's Open findings lacks the failed command:\n%s", open)
	}
	if strings.Contains(open, "reviewer") {
		t.Errorf("a rejected result is presented as a reviewer's verdict:\n%s", open)
	}
}

// test:blueprint-coder-over-cap-ask-carries-reason (D-248): a coder stage that
// cannot get past the check in two rounds hands off, and the owner's retry ask
// carries the check's own words, not a generic text.
func TestBlueprintCoderOverCapAskCarriesReason(t *testing.T) {
	t.Parallel()
	a, _, step := retryWorld(t)
	step("handed_off", 200)
	var what string
	Query(t, a, `SELECT what FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &what)
	if !strings.Contains(what, "privguard") {
		t.Errorf("hand-off ask lacks the gate's reason:\n%s", what)
	}
}
