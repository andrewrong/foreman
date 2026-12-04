package blueprint

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// events returns the input variants of one event name the walk tries in m.
func variants(m Machine, name string) []Event {
	base := Event{Name: name, Head: "h2", DepsDone: true, LeaseOK: true, Reason: "why", Branch: "br",
		SessionID: "s" + string(rune('1'+len(m.SessionIDs)))}
	if name == "max_turns" {
		base.Turns = 40
	}
	switch name {
	case "check_fail", "review_changes", "ci_fail", "merge_conflict":
		var out []Event
		for _, sg := range []string{"a", "b"} {
			for _, h := range []string{"h1", "h2"} {
				e := base
				e.Signature, e.Head = sg, h
				out = append(out, e)
			}
		}
		return out
	case "guardrail_hit", "owner_continue", "owner_grant":
		a, b := base, base
		a.Head, b.Head = "h1", "h2"
		return []Event{a, b}
	case "dispatch":
		a, b, c := base, base, base
		a.DepsDone, b.LeaseOK, c.DepsDone, c.LeaseOK = false, false, false, false
		return []Event{base, a, b, c}
	case "coder_ok":
		w := base
		w.L0Failed = []string{"lint"}
		w.Waiver = &Waiver{Commands: []string{"lint"}, Reason: "tool missing"}
		return []Event{base, w}
	case "owner_raise_cost":
		a := base
		a.Amount = m.CostTotal() + 1
		return []Event{a}
	case "max_turns":
		return []Event{base}
	}
	return []Event{base}
}

// walkCap bounds the breadth-first walk; every state is reached long before it.
const walkCap = 4000

// expand applies every event variant to m, checks the invariants of each
// applicable transition and returns the successor machines.
func expand(t *testing.T, m Machine, events []string) (next []Machine, n int) {
	t.Helper()
	for _, name := range events {
		for _, ev := range variants(m, name) {
			out, err := Decide(m, ev)
			if err != nil {
				if !errors.Is(err, ErrNotApplicable) && !errors.Is(err, ErrInvalid) {
					t.Fatalf("%s/%s: %v", m.State, name, err)
				}
				continue
			}
			n++
			if ierr := CheckInvariants(m, out); ierr != nil {
				t.Fatalf("%s --%s(%s)--> %s: %v", m.State, name, out.RowID, out.To, ierr)
			}
			next = append(next, out.Machine)
		}
	}
	return next, n
}

// withCost returns m with extra spend, standing in for a finished session.
func withCost(m Machine, role string, usd float64) Machine {
	c := m
	c.CostByRole = map[string]float64{}
	for k, v := range m.CostByRole {
		c.CostByRole[k] = v
	}
	c.AddCost(role, usd)
	return c
}

func TestBlueprintInvariantsHoldAfterEveryTransition(t *testing.T) {
	d := loadSpec(t)
	events := d.events()
	seen := map[string]bool{}
	reached := map[string]bool{}
	start := New()
	queue := []Machine{start}
	seen[snapshot(t, start)] = true
	transitions := 0
	for len(queue) > 0 {
		m := queue[0]
		queue = queue[1:]
		reached[m.State] = true
		next, n := expand(t, m, events)
		transitions += n
		if m.State == Queued && m.CostTotal() < 6 {
			next = append(next, withCost(m, "reviewer", 3))
			over := withCost(m, "reviewer", 6) // D-299: over the cap after the automatic raise, so it holds
			over.CostRaises = 1
			next = append(next, over)
		}
		for _, nm := range next {
			if nm.TurnCeiling > 200 || len(seen) >= walkCap {
				continue
			}
			if k := snapshot(t, nm); !seen[k] {
				seen[k] = true
				queue = append(queue, nm)
			}
		}
	}
	for _, s := range d.states() {
		if !reached[s] {
			t.Errorf("state %s was never reached by the walk", s)
		}
	}
	t.Logf("walk: %d machines, %d transitions", len(seen), transitions)
}

// A fresh draft needs to see rejected too: draft_invalid from the seed.
func TestBlueprintInvalidDraftRejectedState(t *testing.T) {
	m := New()
	out, err := Decide(m, Event{Name: "draft_invalid"})
	if err != nil || out.To != Rejected || out.RowID != "B02" || out.Machine.Branch != "" {
		t.Fatalf("%v %+v", err, out)
	}
}

// pair returns a valid transition (coding to checking) to mutate.
func pair(t *testing.T) (Machine, Outcome) {
	r := started(t)
	prev := r.m
	out, err := Decide(prev, r.event("coder_ok"))
	if err != nil {
		t.Fatal(err)
	}
	return prev, out
}

func TestBlueprintInvariantCheckerFlagsViolations(t *testing.T) {
	cases := []struct {
		inv string
		mut func(prev *Machine, out *Outcome)
	}{
		{"inv1", func(p *Machine, o *Outcome) { o.Machine.RepairRounds = 3 }},
		{"inv1", func(p *Machine, o *Outcome) { o.Machine.Counters["infra"] = 5 }},
		{"inv1", func(p *Machine, o *Outcome) { p.RepairRounds = 2; o.Machine.RepairRounds = 0 }},
		{"inv2", func(p *Machine, o *Outcome) { o.Machine.Branch = "other" }},
		{"inv2", func(p *Machine, o *Outcome) { o.Machine.Branch = ""; p.Branch = "" }},
		{"inv3", func(p *Machine, o *Outcome) { o.Machine.Active = "s1" }},
		{"inv3", func(p *Machine, o *Outcome) { o.Machine.SessionIDs = []string{"s1", "s1"} }},
		{"inv3", func(p *Machine, o *Outcome) {
			o.Mode, o.Session = "repair1", "s7"
			o.Machine.State = Coding
			o.Machine.Active = "s7"
		}},
		{"inv3", func(p *Machine, o *Outcome) {
			o.Mode, o.Session = "repair2", "s1"
			o.Machine.State = Coding
			o.Machine.Active = "s1"
		}},
		{"inv4", func(p *Machine, o *Outcome) {
			o.To, o.Machine.State = HandedOff, HandedOff
			o.Effects = []string{"create_run:reviewer"}
		}},
		{"inv4", func(p *Machine, o *Outcome) { p.State = HandedOff; o.RowID = "B20" }},
		{"inv5", func(p *Machine, o *Outcome) { o.Machine.State, o.To = "bogus", "bogus" }},
		{"inv5", func(p *Machine, o *Outcome) { p.State = Done }},
		{"inv6", func(p *Machine, o *Outcome) {
			p.Pending = []string{Checking, Reviewing, CIWait, Merging}
			o.To, o.Machine.State = Merging, Merging
		}},
		{"inv6", func(p *Machine, o *Outcome) {
			p.Pending = []string{Reviewing}
			o.To, o.Machine.State, o.Machine.Merged = Done, Done, 1
		}},
		{"inv7", func(p *Machine, o *Outcome) { p.Turns = 50; o.Machine.Turns = 40 }},
		{"inv7", func(p *Machine, o *Outcome) {
			o.To, o.Machine.State, o.Machine.Hold, o.Machine.OpenAsk = HoldTurns, HoldTurns, "turns", true
			o.Machine.Turns = 60
		}},
		{"inv7", func(p *Machine, o *Outcome) { o.Machine.TurnCeiling = 50 }},
		{"inv8", func(p *Machine, o *Outcome) {
			o.To, o.Machine.State, o.Machine.Hold, o.Machine.OpenAsk = HoldCost, HoldCost, "cost", true
		}},
		{"inv8", func(p *Machine, o *Outcome) {
			o.To, o.Machine.State, o.Machine.Hold, o.Machine.OpenAsk = HoldCost, HoldCost, "cost", true
			o.Machine.CostByRole = map[string]float64{"coder": 9}
			o.Effects = []string{"create_run:reviewer"}
		}},
		{"inv8", func(p *Machine, o *Outcome) { o.Machine.CostCap = 1 }},
		{"inv9", func(p *Machine, o *Outcome) { o.Effects = []string{"create_run:planner"} }},
		{"inv9", func(p *Machine, o *Outcome) { o.Effects = []string{"create_run:rescuer"} }},
		{"inv10", func(p *Machine, o *Outcome) {
			o.To, o.Machine.State, o.Machine.Hold, o.Machine.OpenAsk = HoldEnv, HoldEnv, "env", false
		}},
		{"inv10", func(p *Machine, o *Outcome) { o.Machine.Hold = "env" }},
		{"inv10", func(p *Machine, o *Outcome) { o.Machine.OpenAsk = true }},
		{"inv11", func(p *Machine, o *Outcome) { o.To, o.Machine.State, o.Machine.Merged = Done, Done, 0 }},
		{"inv11", func(p *Machine, o *Outcome) { o.Machine.Merged = 2 }},
		{"inv12", func(p *Machine, o *Outcome) {
			o.Machine.Waivers = []Waiver{{Commands: []string{"a"}, Failed: []string{"a"}}}
		}},
		{"inv12", func(p *Machine, o *Outcome) {
			o.Machine.Waivers = []Waiver{{Commands: []string{"a"}, Reason: "r", Failed: []string{"a", "b"}}}
		}},
		{"inv13", func(p *Machine, o *Outcome) { o.Machine.PostHandoff = true; o.Machine.RepairRounds = 1 }},
		{"inv13", func(p *Machine, o *Outcome) {
			o.Machine.PostHandoff, o.Machine.RepairRounds = true, 2
			o.Effects = []string{"create_run:coder(mode=next_session)"}
		}},
		{"inv13", func(p *Machine, o *Outcome) {
			o.Machine.PostHandoff, o.Machine.RepairRounds = true, 2
			o.To, o.Machine.State, o.Machine.NextSession = Queued, Queued, "repair"
		}},
	}
	pv, ok := pair(t)
	if err := CheckInvariants(pv, ok); err != nil {
		t.Fatalf("the unmodified transition must pass: %v", err)
	}
	for i, c := range cases {
		p, o := pair(t)
		o.Machine.Counters = map[string]int{}
		o.Effects = nil
		c.mut(&p, &o)
		err := CheckInvariants(p, o)
		if err == nil || !strings.HasPrefix(err.Error(), c.inv+":") {
			t.Errorf("case %d: want %s violation, got %v", i, c.inv, err)
		}
	}
	// All thirteen are covered by at least one negative case.
	for n := 1; n <= 13; n++ {
		id := "inv" + string(rune('0'+n/10)) + string(rune('0'+n%10))
		if n < 10 {
			id = "inv" + string(rune('0'+n))
		}
		if !slices.ContainsFunc(cases, func(c struct {
			inv string
			mut func(prev *Machine, out *Outcome)
		}) bool {
			return c.inv == id
		}) {
			t.Errorf("%s has no negative case", id)
		}
	}
}
