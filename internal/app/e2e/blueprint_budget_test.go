package e2e_test

import (
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
)

// A requirement estimated at 450 lines starts with 250 turns and $15 (D-642).
func TestBlueprintSizedRequirementBudget(t *testing.T) {
	t.Parallel()
	_, a, clk := BlueprintWorld(t)
	InsertBlueprintReq(t, a)
	SqlExec(t, a, `UPDATE requirements SET spec = json_set(spec, '$.sizing', json_object('est_lines', 450))`)
	DriveBlueprint(t, a, clk, 120, "done")
	if ceil, limit := BpField(t, a, "$.turn_ceiling"), BpField(t, a, "$.cost_cap"); ceil != "250" || limit != "15" {
		t.Errorf("ceiling %s cap %s, want 250 and 15", ceil, limit)
	}
}

// The ask a turn ceiling raises counts the cost of the run that hit it, once.
func TestBlueprintTurnsAskCountsTheLastRun(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, Crashed(50, 2.25))
	_, a, clk, _ := WorldWith(t, q, 50)
	InsertBlueprintReq(t, a)
	SqlExec(t, a, `UPDATE requirements SET bp = json_object('state', 'drafted', 'turns', 60, 'turn_ceiling', 100, 'cost_cap', 5, 'cost_by_role', json_object('intake', 1))`)
	DriveBlueprint(t, a, clk, 10, "hold_turns")
	var ask string
	Query(t, a, `SELECT what FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &ask)
	if !strings.Contains(ask, "累计费用 $3.25") {
		t.Errorf("ask %s, want the total $3.25", ask)
	}
	if got := BpField(t, a, "$.cost_by_role.coder"); got != "2.25" {
		t.Errorf("coder cost %s, want 2.25 booked once", got)
	}
}

// A reviewer run that itself crosses the cap is seen by the guard of its own
// end: the first overrun raises the cap before the retry starts.
func TestBlueprintCostGuardCountsTheLastRun(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	q.Push(api.RoleReviewer, scripted.Script{Actions: []scripted.Action{{Say: "no verdict"},
		{Finish: &scripted.Finish{Turns: 1, CostUSD: 3, Input: 10, Output: 2, Text: "no verdict"}}}})
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	_, a, clk, _ := WorldWith(t, q, 50)
	InsertBlueprintReq(t, a)
	SqlExec(t, a, `UPDATE requirements SET bp = json_object('state', 'drafted', 'turn_ceiling', 100, 'cost_cap', 5, 'cost_by_role', json_object('intake', 4))`)
	DriveBlueprint(t, a, clk, 120, "done")
	if raises, limit := BpField(t, a, "$.cost_raises"), BpField(t, a, "$.cost_cap"); raises != "1" || strings.TrimSuffix(limit, ".0") != "12" {
		t.Errorf("raises %s cap %s, want 1 and 12", raises, limit)
	}
	if got := BpField(t, a, "$.cost_by_role.reviewer"); got != "3.0" && got != "3" {
		t.Errorf("reviewer cost %s, want 3 booked once", got)
	}
}
