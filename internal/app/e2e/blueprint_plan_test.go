package e2e

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
)

// seedPlanPending marks the requirement as one whose tests are not planned yet
// (the table's drafted row does it from the flip on; D-247).
func seedPlanPending(t *testing.T, a *app.App) {
	t.Helper()
	sqlExec(t, a, `UPDATE requirements SET bp = json_object('state', 'drafted', 'plan', 'pending', 'cost_cap', 50, 'turn_ceiling', 100) WHERE id = 'R-m1'`)
}

// driveCollecting is driveBlueprint that also copies every run's context.md out
// before the run directory is removed.
func driveCollecting(t *testing.T, f *Fixture, a *app.App, clk interface{ Advance(time.Duration) }, max int, want string, contexts map[string]string) {
	t.Helper()
	var st string
	for tick := 1; tick <= max && st != want; tick++ {
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(context.Background()); err != nil {
			t.Fatalf("tick %d: %v", tick, err)
		}
		a.Sched.WaitSessions()
		ms, _ := filepath.Glob(filepath.Join(f.Home, "runs", "*", "context.md"))
		for _, m := range ms {
			if b, err := os.ReadFile(m); err == nil {
				contexts[filepath.Base(filepath.Dir(m))] = string(b)
			}
		}
		Query(t, a, `SELECT COALESCE(json_extract(bp, '$.state'), 'drafted') FROM requirements WHERE id = 'R-m1'`, &st)
	}
	if st != want {
		var bp string
		Query(t, a, `SELECT bp FROM requirements WHERE id = 'R-m1'`, &bp)
		t.Fatalf("blueprint state %q after %d ticks, want %s; bp=%s", st, max, want, bp)
	}
}

// test:blueprint-plan-stage-runs-author (D-247): a requirement whose plan is
// pending runs the author first, in its own session; the program checks the
// head (only tests, red for the right reason) and only then does the coder run.
func TestBlueprintPlanStageRunsAuthor(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleAuthor, AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst}))
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo}))
	f, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	seedPlanPending(t, a)
	driveCollecting(t, f, a, clk, 200, "done", map[string]string{})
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

// test:blueprint-plan-feedback-same-session (D-247): a head the gate refuses
// goes back to the same author session with the gate's words in its brief, and
// the finding closes once the plan passes.
func TestBlueprintPlanFeedbackSameSession(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleAuthor, AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst, "notes.md": "stray\n"}))
	fix := AuthorCommits("remove the stray file", nil)
	fix.Actions = append([]scripted.Action{{Git: []string{"rm", "-q", "-f", "notes.md"}}}, fix.Actions...)
	fix.NeedResume = true // the scripted harness refuses --resume without the first run's transcript
	q.Push(api.RoleAuthor, fix)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo}))
	f, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	seedPlanPending(t, a)
	contexts := map[string]string{}
	driveCollecting(t, f, a, clk, 200, "done", contexts)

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
		s.NeedResume = i > 0 // later rounds go back to the same author session
		q.Push(api.RoleAuthor, s)
	}
	f, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	seedPlanPending(t, a)
	driveCollecting(t, f, a, clk, 200, "handed_off", map[string]string{})
	var text string
	Query(t, a, `SELECT message FROM notify_queue WHERE req_id = 'R-m1' AND kind = 'handoff'`, &text)
	if !strings.Contains(text, "sum.go") || !strings.Contains(text, "test files") {
		t.Errorf("hand-off message lacks the gate's reason:\n%s", text)
	}
}
