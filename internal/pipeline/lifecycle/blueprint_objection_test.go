package lifecycle

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// test:coder-objection-finding-for-author (D-249): the coder's objection reaches
// the author as an open finding in the author's own scope, in the coder's words,
// and does not touch the coder's scope.
func TestCoderObjectionFindingForAuthor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	e.req("R-o-1", "")
	m := blueprint.New()
	m.State, m.Branch, m.Plan, m.PlanHead = blueprint.Coding, "foreman/R-o-1", "done", "plan-head"
	e.seed("R-o-1", m)
	out, err := e.bp.Apply(ctx, "R-o-1", blueprint.Event{Name: "coder_objection", Detail: "TestSum expects 4 for Sum(1, 2), the checklist says 3"})
	if err != nil {
		t.Fatal(err)
	}
	if out.To != blueprint.Queued {
		t.Fatalf("moved to %s, want queued", out.To)
	}
	var n int
	var tail, problem, status string
	e.scan(`SELECT count(*) FROM findings WHERE scope = 'R-o-1/P1' AND kind = 'check'`, &n)
	if n != 1 {
		t.Fatalf("%d plan findings, want 1", n)
	}
	e.scan(`SELECT log_tail, problem, status FROM findings WHERE scope = 'R-o-1/P1' AND kind = 'check'`, &tail, &problem, &status)
	if status != "open" || !strings.Contains(tail, "TestSum expects 4 for Sum(1, 2), the checklist says 3") || !strings.Contains(problem, "coder") {
		t.Errorf("finding status %q problem %q log %q", status, problem, tail)
	}
	e.scan(`SELECT count(*) FROM findings WHERE scope = 'R-o-1/S1'`, &n)
	if n != 0 {
		t.Errorf("%d findings in the coder's scope, want 0", n)
	}
}
