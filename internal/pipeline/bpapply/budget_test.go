package bpapply

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/spec/model"
)

func sizedSpec(t *testing.T, estLines int, parts ...int) string {
	t.Helper()
	one := func(n int) model.Spec {
		s := model.Spec{Title: "t", Goal: "g", Change: []string{"c"}}
		if n > 0 {
			s.Sizing = &model.Sizing{EstLines: n}
		}
		return s
	}
	top := one(estLines)
	if len(parts) > 0 {
		top = one(parts[0])
		for _, n := range parts {
			top.Parts = append(top.Parts, one(n))
		}
	}
	b, err := json.Marshal(top)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (e *bpEnv) apply(id string, ev blueprint.Event) {
	e.t.Helper()
	if _, err := e.bp.Apply(context.Background(), id, ev); err != nil {
		e.t.Fatalf("%s %s: %v", id, ev.Name, err)
	}
}

func (e *bpEnv) wantBudget(id string, turns int, usd float64) {
	e.t.Helper()
	if m := e.machine(id); m.TurnCeiling != turns || m.CostCap != usd {
		e.t.Errorf("%s: ceiling %d cap %v, want %d and %v", id, m.TurnCeiling, m.CostCap, turns, usd)
	}
}

// atCheck puts id in checking with the given spend, ready for a cost-guarded
// check_pass.
func (e *bpEnv) atCheck(id string, spent float64) {
	e.t.Helper()
	m := e.machine(id)
	m.State, m.Active = blueprint.Checking, ""
	m.CostByRole = map[string]float64{"coder": spent}
	e.seed(id, m)
}

// The estimate picks the starting ceiling and cap (D-642).
func TestBlueprintBudgetBySize(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	for i, c := range []struct {
		est, turns int
		usd        float64
	}{{0, 100, 5}, {1, 100, 5}, {199, 100, 5}, {200, 150, 8}, {399, 150, 8}, {400, 250, 15}, {900, 250, 15}} {
		id := "R-s-" + strconv.Itoa(i)
		e.req(id, sizedSpec(t, c.est))
		e.apply(id, blueprint.Event{Name: "draft_valid", Branch: "foreman/" + id})
		t.Logf("est_lines %d", c.est)
		e.wantBudget(id, c.turns, c.usd)
	}
}

// A tier's cap is not an owner's raise: the first overrun still raises once by
// itself, the second asks.
func TestBlueprintBudgetTierCapRaisesOnce(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	e.req("R-t-1", sizedSpec(t, 400))
	e.toCoding("R-t-1")
	e.atCheck("R-t-1", 14)
	e.apply("R-t-1", blueprint.Event{Name: "check_pass", SessionID: "R-t-1/r1"})
	if m := e.machine("R-t-1"); m.State != blueprint.Reviewing || m.CostRaises != 0 || m.CostCap != 15 {
		t.Fatalf("under the tier cap: %s cap %v raises %d", m.State, m.CostCap, m.CostRaises)
	}
	e.atCheck("R-t-1", 16)
	e.apply("R-t-1", blueprint.Event{Name: "check_pass", SessionID: "R-t-1/r2"})
	if m := e.machine("R-t-1"); m.State != blueprint.Reviewing || m.CostRaises != 1 || m.CostCap != 21 {
		t.Fatalf("first overrun: %s cap %v raises %d", m.State, m.CostCap, m.CostRaises)
	}
	e.atCheck("R-t-1", 22)
	e.apply("R-t-1", blueprint.Event{Name: "check_pass", SessionID: "R-t-1/r3"})
	var ask string
	e.scan(`SELECT what || changes FROM asks WHERE req_id = 'R-t-1'`, &ask)
	if m := e.machine("R-t-1"); m.State != blueprint.HoldCost || !strings.Contains(ask, "$22.00") || !strings.Contains(ask, "$21") {
		t.Fatalf("second overrun: %s ask %q", m.State, ask)
	}
}

// Each part gets the tier of its own estimate on top of what is used (D-642).
func TestBlueprintBudgetPartSwitch(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	e.req("R-b-1", sizedSpec(t, 0, 100, 450, 250))
	e.apply("R-b-1", blueprint.Event{Name: "draft_valid", Branch: "foreman/R-b-1", Parts: 3})
	e.wantBudget("R-b-1", 100, 5)
	approve := func(turns int, spent float64) {
		m := e.machine("R-b-1")
		m.State, m.Turns = blueprint.Reviewing, turns
		m.CostByRole = map[string]float64{"coder": spent}
		e.seed("R-b-1", m)
		e.apply("R-b-1", blueprint.Event{Name: "review_approve", Head: "h"})
	}
	approve(40, 3)
	e.wantBudget("R-b-1", 290, 18) // part two is 450 lines: 40+250, 3+15
	// The tier cap of the new part is not a raise: its first overrun raises itself.
	e.atCheck("R-b-1", 19)
	e.apply("R-b-1", blueprint.Event{Name: "check_pass", SessionID: "R-b-1/r1"})
	if m := e.machine("R-b-1"); m.CostRaises != 1 || m.CostCap != 24 {
		t.Fatalf("part two's first overrun: cap %v raises %d", m.CostCap, m.CostRaises)
	}
	approve(60, 20)
	e.wantBudget("R-b-1", 290, 28) // part three is 250 lines: the ceiling never falls; 20+8
}

// Requirements already in flight keep what they have, raises included.
func TestBlueprintBudgetKeepsInFlight(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	e.req("R-f-1", sizedSpec(t, 0))
	m := blueprint.New()
	m.TurnCeiling, m.CostCap = 300, 12
	e.seed("R-f-1", m)
	e.apply("R-f-1", blueprint.Event{Name: "draft_valid", Branch: "foreman/R-f-1"})
	e.wantBudget("R-f-1", 300, 12)

	// Stored before D-642, an owner raise recorded only as a higher cap.
	e.req("R-f-2", sizedSpec(t, 450))
	e.exec(`UPDATE requirements SET bp = json_object('state', 'checking', 'branch', 'foreman/R-f-2', 'turn_ceiling', 200, 'cost_cap', 10.55, 'cost_by_role', json_object('coder', 11)) WHERE id = 'R-f-2'`)
	e.apply("R-f-2", blueprint.Event{Name: "check_pass", SessionID: "R-f-2/r1"})
	e.wantBudget("R-f-2", 200, 10.55)
	if got := e.machine("R-f-2"); got.State != blueprint.HoldCost {
		t.Errorf("a raised requirement over its cap is %s, want hold_cost", got.State)
	}

	// A part switch keeps a ceiling the owner raised.
	e.req("R-f-3", sizedSpec(t, 0, 50, 250))
	m = blueprint.New()
	m.State, m.Branch, m.PartsTotal, m.TurnCeiling, m.Turns = blueprint.Reviewing, "foreman/R-f-3", 2, 400, 50
	e.seed("R-f-3", m)
	e.apply("R-f-3", blueprint.Event{Name: "review_approve", Head: "h"})
	e.wantBudget("R-f-3", 400, 8)
}

// The turn ceiling that asks is the tier's, and continuing adds 100.
func TestBlueprintBudgetTurnAsk(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	e.req("R-h-1", sizedSpec(t, 250))
	e.toCoding("R-h-1")
	m := e.machine("R-h-1")
	m.Turns = 120
	e.seed("R-h-1", m)
	e.apply("R-h-1", blueprint.Event{Name: "max_turns", Turns: 29})
	if got := e.machine("R-h-1"); got.State != blueprint.Queued {
		t.Fatalf("149 turns of 150: %s", got.State)
	}
	e.apply("R-h-1", blueprint.Event{Name: "dispatch", DepsDone: true, LeaseOK: true, SessionID: "R-h-1/c2"})
	e.apply("R-h-1", blueprint.Event{Name: "max_turns", Turns: 1})
	var ask string
	e.scan(`SELECT what FROM asks WHERE req_id = 'R-h-1'`, &ask)
	if got := e.machine("R-h-1"); got.State != blueprint.HoldTurns || !strings.Contains(ask, "已用 150 回合，达到上限 150") {
		t.Fatalf("150 turns: %s ask %s", got.State, ask)
	}
	e.apply("R-h-1", blueprint.Event{Name: "owner_continue"})
	e.wantBudget("R-h-1", 250, 8)
}
