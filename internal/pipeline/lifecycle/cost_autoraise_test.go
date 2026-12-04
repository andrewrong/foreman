package lifecycle

import (
	"context"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// TestBlueprintFirstCostBreachRaisesWithoutAsking (D-299): the first time a
// requirement is over its cap foreman raises it by itself (the effect of the
// owner's "raise"): no ask row, no notice for the owner, a higher cap and the
// requirement runs on. The second breach holds, creates the H4 ask and queues
// the owner's message.
func TestBlueprintFirstCostBreachRaisesWithoutAsking(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	e.req("R-p-9", "")
	e.toCoding("R-p-9")
	m := e.machine("R-p-9")
	m.State, m.Active = blueprint.Checking, ""
	m.CostByRole = map[string]float64{"coder": 5.55}
	e.seed("R-p-9", m)
	if _, err := e.bp.Apply(ctx, "R-p-9", blueprint.Event{Name: "check_pass", SessionID: "R-p-9/r1"}); err != nil {
		t.Fatal(err)
	}
	got := e.machine("R-p-9")
	if got.State != blueprint.Reviewing || got.CostCap != 10.55 || got.CostRaises != 1 || got.OpenAsk {
		t.Fatalf("after the first breach: state %s cap %v raises %d ask %v", got.State, got.CostCap, got.CostRaises, got.OpenAsk)
	}
	for _, table := range []string{"asks", "notify_queue"} {
		var n int
		e.scan(`SELECT count(*) FROM `+table+` WHERE req_id = 'R-p-9'`, &n)
		if n != 0 {
			t.Errorf("%d %s rows after the first breach, want none", n, table)
		}
	}

	// Second breach: the machine is over the raised cap and asks.
	got.State = blueprint.Checking
	got.Active = ""
	got.CostByRole = map[string]float64{"coder": 11}
	e.seed("R-p-9", got)
	if _, err := e.bp.Apply(ctx, "R-p-9", blueprint.Event{Name: "check_pass", SessionID: "R-p-9/r2"}); err != nil {
		t.Fatal(err)
	}
	if h := e.machine("R-p-9"); h.State != blueprint.HoldCost || !h.OpenAsk {
		t.Fatalf("after the second breach: state %s ask %v", h.State, h.OpenAsk)
	}
	var item, status string
	e.scan(`SELECT h_item, status FROM asks WHERE req_id = 'R-p-9'`, &item, &status)
	if item != "H4" || status != "open" {
		t.Fatalf("second breach ask %s %s, want an open H4", item, status)
	}
}
