package e2e

import (
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
)

// test:blueprint-plan-spec-conflict-hands-off (D-275): an author that reports
// spec_conflict in test_planning is not retried: it runs once, the requirement
// goes to handed_off with no plan round spent, and the owner's notice carries
// the title, the author's reason and a suggested action, with a reply-able ask.
func TestBlueprintPlanSpecConflictHandsOff(t *testing.T) {
	t.Parallel()
	const note = "behaviour already shipped in #4489, Red-first cannot hold"
	q := NewScriptQueue(t)
	q.Push(api.RoleAuthor, AuthorSpecConflict(note))
	_, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 200, "handed_off")

	var authors int
	Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-m1' AND role = 'author'`, &authors)
	if authors != 1 {
		t.Errorf("author ran %d times, want 1", authors)
	}
	if got := bpField(t, a, "$.counters.plan_rounds"); got != "" && got != "0" {
		t.Errorf("plan_rounds = %q, a spec conflict is not a plan round", got)
	}
	var text string
	Query(t, a, `SELECT message FROM notify_queue WHERE req_id = 'R-m1' AND kind = 'handoff'`, &text)
	for _, want := range []string{"R-m1", "add Sum", note, "spec_conflict", "建议", "放弃", "改写"} {
		if !strings.Contains(text, want) {
			t.Errorf("notice lacks %q:\n%s", want, text)
		}
	}
	var askID, options string
	Query(t, a, `SELECT id, options FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &askID, &options)
	if !strings.HasPrefix(askID, "Q-") || !strings.Contains(options, `"drop"`) || !strings.Contains(options, `"retry"`) {
		t.Errorf("ask %q options %s, want a Q- ask with retry and drop", askID, options)
	}
}

// test:blueprint-plan-fail-keeps-two-rounds (D-275): an ordinary plan failure
// still gets its two retries: the author runs three times before the hand-off.
func TestBlueprintPlanFailKeepsTwoRounds(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	for i := range 3 {
		round := strings.Repeat("// round\n", i)
		s := AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst + round, "sum.go": SumGo + round})
		s.NeedResume = i > 0
		q.Push(api.RoleAuthor, s)
	}
	_, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 200, "handed_off")
	var authors int
	Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-m1' AND role = 'author'`, &authors)
	if authors != 3 {
		t.Errorf("author ran %d times, want 3", authors)
	}
}
