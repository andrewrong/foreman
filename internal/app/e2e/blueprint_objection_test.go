package e2e

import (
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
)

// test:blueprint-coder-objection-reaches-author (D-249): a coder that cannot
// satisfy the author's tests says so in a structured result; the objection goes
// back to the same author session in its Previous failure, in the coder's words,
// the author's revised tests are gated again, and the requirement reaches done.
// The objection is not a coder round: no repair round is spent.
func TestBlueprintCoderObjectionReachesAuthor(t *testing.T) {
	t.Parallel()
	const note = "TestSum is unsatisfiable: the checklist says Sum adds, the test expects a product"
	q := NewScriptQueue(t)
	q.Push(api.RoleAuthor, AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst}))
	fix := AuthorCommits("revise the tests", map[string]string{"sum_test.go": SumTst + "// revised\n"})
	fix.NeedResume = true
	q.Push(api.RoleAuthor, fix)
	q.Push(api.RoleCoder, CoderObjects(note))
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo}))
	f, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	contexts := map[string]string{}
	driveBlueprint(t, a, clk, 300, "done", collectContexts(f, contexts))

	var second string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'author' ORDER BY length(id) DESC, id DESC LIMIT 1`, &second)
	if prev := Sections(contexts[second])["Previous failure"]; !strings.Contains(prev, note) {
		t.Errorf("the author's second Previous failure lacks the coder's note:\n%s", prev)
	}
	if q.Launches(api.RoleAuthor) != 2 || q.Launches(api.RoleCoder) != 2 {
		t.Errorf("launches author %d coder %d, want 2 and 2", q.Launches(api.RoleAuthor), q.Launches(api.RoleCoder))
	}
	if got := bpField(t, a, "$.repair_rounds"); got != "" && got != "0" {
		t.Errorf("repair_rounds = %q after an objection, want none spent", got)
	}
	if got := bpField(t, a, "$.counters.objections"); got != "1" {
		t.Errorf("objections = %q, want 1", got)
	}
}

// test:blueprint-coder-test-edit-reaches-coder (D-249): a coder that changes a
// test file the author wrote is stopped by the check before any command runs;
// the coder's next run gets the file names and the way out (an objection) as its
// Previous failure, and a coder that puts the file back passes.
func TestBlueprintCoderTestEditReachesCoder(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleAuthor, AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst}))
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo, "sum_test.go": SumTst + "// loosened\n"}))
	back := CoderCommits("put the test back", map[string]string{"sum_test.go": SumTst})
	back.NeedResume = true
	q.Push(api.RoleCoder, back)
	f, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	contexts := map[string]string{}
	driveBlueprint(t, a, clk, 300, "done", collectContexts(f, contexts))

	var second string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id) DESC, id DESC LIMIT 1`, &second)
	prev := Sections(contexts[second])["Previous failure"]
	for _, want := range []string{"sum_test.go", "objection"} {
		if !strings.Contains(prev, want) {
			t.Errorf("the coder's second Previous failure lacks %q:\n%s", want, prev)
		}
	}
	if q.Launches(api.RoleAuthor) != 1 {
		t.Errorf("%d author launches, want 1: a test edit is the coder's to undo", q.Launches(api.RoleAuthor))
	}
}

// test:blueprint-second-objection-asks-owner (D-249): the coder may object once
// per requirement; a second objection hands the requirement off and the owner's
// ask carries the coder's own words.
func TestBlueprintSecondObjectionAsksOwner(t *testing.T) {
	t.Parallel()
	const note = "still unsatisfiable after the revision: TestSum wants a product"
	q := NewScriptQueue(t)
	q.Push(api.RoleAuthor, AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst}))
	fix := AuthorCommits("revise the tests", map[string]string{"sum_test.go": SumTst + "// revised\n"})
	fix.NeedResume = true
	q.Push(api.RoleAuthor, fix)
	q.Push(api.RoleCoder, CoderObjects("first objection"))
	q.Push(api.RoleCoder, CoderObjects(note))
	_, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 300, "handed_off")
	var text string
	Query(t, a, `SELECT message FROM notify_queue WHERE req_id = 'R-m1' AND kind = 'handoff'`, &text)
	if !strings.Contains(text, note) {
		t.Errorf("hand-off message lacks the coder's note:\n%s", text)
	}
	if q.Launches(api.RoleAuthor) != 2 {
		t.Errorf("%d author launches, want 2", q.Launches(api.RoleAuthor))
	}
}
