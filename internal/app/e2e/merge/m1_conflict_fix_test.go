package merge

import (
	"encoding/json"
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/scripted"
)

// resultOK reports ok with the fix step's acceptance ids (finding ids).
func resultOK(ids []string, evidence string) scripted.Action {
	var acc []string
	for _, id := range ids {
		acc = append(acc, `{"id":"`+id+`","result":"pass","evidence":"`+evidence+`"}`)
	}
	return scripted.Action{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"coder","status":"ok","commits":["{{HEAD}}"],"acceptance":[` +
		strings.Join(acc, ",") + `]}`}}
}

// conflictScenario drives a requirement to S58: the PR and the default branch
// changed the same line, update-branch answers 422. It returns the fix step's
// acceptance ids (finding ids) so that the coder script can report them.
func conflictScenario(t *testing.T) (*Scenario, []string) {
	t.Helper()
	return conflictScenarioOn(t, NewScenario(t))
}

// conflictScenarioOn is conflictScenario over a scenario made by the caller.
func conflictScenarioOn(t *testing.T, s *Scenario) (*Scenario, []string) {
	t.Helper()
	s.F.PushMain(map[string]string{"README.txt": readme("first", "last")}, "add readme")
	s.Q.Push("coder", CoderCommits("edit readme", map[string]string{"sum.go": SumGo, "sum_test.go": SumTst,
		"README.txt": readme("pr edit", "last")}))
	s.AtStep(Step2, "queued", "merge", "", 80)
	s.F.PushMain(map[string]string{"README.txt": readme("main edit", "last")}, "main edits the same line")
	s.AtStep(Step2, "waiting", "merge", "fix", 40)
	var acc string
	Query(t, s.App, `SELECT acceptance FROM steps WHERE id = '`+ReqID+`/S3'`, &acc)
	var ids []string
	if err := json.Unmarshal([]byte(acc), &ids); err != nil || len(ids) != 1 {
		t.Fatalf("fix step acceptance %q", acc)
	}
	return s, ids
}

// test:merge-conflict-coder-solves-and-merges (D-197, S58): GitHub answers 422
// for update-branch. The coder of the fix step is told the conflicting file
// and the ref of the default branch tip, follows it literally (a merge), and
// the requirement goes through check, integrate and merge without owner help.
func TestMergeConflictCoderSolvesAndMerges(t *testing.T) {
	t.Parallel()
	s, ids := conflictScenario(t)
	s.Q.Push("coder", scripted.Script{Actions: []scripted.Action{
		{Git: []string{"merge", "--no-edit", "-X", "theirs", "refs/foreman/default"}},
		{Write: &scripted.Write{Path: "README.txt", Content: readme("main edit and pr edit", "last")}},
		{Git: []string{"add", "-A"}},
		{Git: []string{"commit", "-q", "-m", "combine both edits"}},
		resultOK(ids, "merged"),
		{Finish: &scripted.Finish{Turns: 2, Input: 100, Output: 20, Text: "done"}},
	}})
	s.Finish()

	coders := s.RunsOf("coder")
	if len(coders) < 2 {
		t.Fatalf("%d coder runs, want the fix step's run too", len(coders))
	}
	brief := s.RawContext(coders[1].ID)
	for _, want := range []string{"README.txt", "git merge refs/foreman/default"} {
		if !strings.Contains(brief, want) {
			t.Errorf("the fix coder's brief lacks %q:\n%s", want, brief)
		}
	}
	if len(s.Gh.Merges) != 1 {
		t.Fatalf("merges %+v, want exactly one after the coder resolved the conflict", s.Gh.Merges)
	}
}

// test:merge-conflict-coder-without-commit-escalates (D-197): a coder that
// reports ok without any commit (what the live requirements did) is stopped
// by the existing limits, no new one: the fix step's check meets the same
// conflict (check_fail, same signature) and goes straight to the rescuer; the
// requirement is not merged and no second fix step or coder run follows.
func TestMergeConflictCoderWithoutCommitEscalates(t *testing.T) {
	t.Parallel()
	s, ids := conflictScenario(t)
	s.Q.Push("coder", scripted.Script{Actions: []scripted.Action{
		resultOK(ids, "nothing to do"),
		{Finish: &scripted.Finish{Turns: 1, Input: 10, Output: 2, Text: "done"}},
	}})
	s.Q.Push("rescuer", scripted.Script{Actions: []scripted.Action{
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"rescuer","status":"ok","decision":"ask_owner","note":"the coder did not resolve the conflict","ask":{"category":"E","title":"Resolve the conflict by hand?",` +
			`"situation":"The coder reported success without a commit and the branch still conflicts with the default branch.",` +
			`"options":[{"id":"replan","label":"Replan","effect":"The planner rewrites the steps; costs one more planner run."},` +
			`{"id":"drop","label":"Drop it","effect":"The requirement ends and its work is discarded."}],` +
			`"recommended":"replan","facts":[{"text":"README.txt conflicts","source":"README.txt:1"}],"inferred":["the coder skipped the merge"]}`}},
		{Finish: &scripted.Finish{Turns: 3, Input: 300, Output: 30, Text: "decided"}}}})
	s.Until(60, "an owner question", func() bool { return len(s.OpenAsks()) > 0 })

	if len(s.Gh.Merges) != 0 {
		t.Errorf("merged despite an unresolved conflict: %+v", s.Gh.Merges)
	}
	if n := len(s.RunsOf("coder")); n != 2 { // the requirement's step and the one fix step
		t.Errorf("%d coder runs, want 2 (no loop)", n)
	}
	if n := s.Count("S58"); n != 1 {
		t.Errorf("S58 fired %d times, want 1", n)
	}
}
