package lifecycle

import (
	"context"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// test:ask-closed-at (D-541): the owner's answer stamps the moment the ask
// closed, so the time report can show how long the requirement was held.
func TestAskClosedAt(t *testing.T) {
	ctx := context.Background()
	e := newBPEnv(t)
	e.head = "pre"
	e.bp.RemoteHead = func(context.Context, string) (string, error) { return "merge", nil }
	e.req("R-p-8", "")
	m := blueprint.New()
	m.State, m.Branch, m.Plan = blueprint.CIWait, "foreman/R-p-8", "done"
	m.SessionIDs = []string{"s1"}
	m.RepairRounds = blueprint.RepairCap
	m.Counters = map[string]int{"ci_extra_round": 1}
	e.seed("R-p-8", m)
	if _, err := e.bp.Apply(ctx, "R-p-8", blueprint.Event{Name: "ci_fail", Head: "merge", Signature: "sigC", Detail: "job failed"}); err != nil {
		t.Fatal(err)
	}
	var id, closed string
	e.scan(`SELECT id FROM asks WHERE req_id = 'R-p-8' AND status = 'open'`, &id)
	e.scan(`SELECT coalesce(closed_at, '') FROM asks WHERE id = '`+id+`'`, &closed)
	if closed != "" {
		t.Fatalf("open ask has closed_at %q", closed)
	}
	if err := e.bp.OwnerAnswer(ctx, "R-p-8", id, "retry"); err != nil {
		t.Fatal(err)
	}
	e.scan(`SELECT coalesce(closed_at, '') FROM asks WHERE id = '`+id+`'`, &closed)
	if closed == "" {
		t.Fatal("answered ask has no closed_at")
	}
}
