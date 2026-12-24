package blueprint

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestBlueprintSpecTableConsistent(t *testing.T) {
	d := loadSpec(t)
	if len(Table()) != len(d.Blueprint.Table) {
		t.Fatalf("Go table has %d rows, spec %d", len(Table()), len(d.Blueprint.Table))
	}
	byID := map[string]Row{}
	for _, row := range Table() {
		byID[row.ID] = row
	}
	for _, want := range d.Blueprint.Table {
		got, ok := byID[want.ID]
		if !ok {
			t.Errorf("spec row %s is not in the Go table", want.ID)
			continue
		}
		if got.ID != want.ID || got.Event != want.Event || !reflect.DeepEqual(got.From, want.From) {
			t.Errorf("%s: header %v/%s/%v vs spec %v/%s/%v", want.ID, got.ID, got.Event, got.From, want.ID, want.Event, want.From)
		}
		if got.To != want.To || !reflect.DeepEqual(got.Effects, want.Effects) {
			t.Errorf("%s: to/effects %q %v vs spec %q %v", want.ID, got.To, got.Effects, want.To, want.Effects)
		}
		if len(got.Guard) != len(want.Guard) || (len(want.Guard) > 0 && !reflect.DeepEqual(got.Guard, want.Guard)) {
			t.Errorf("%s: guard %v vs spec %v", want.ID, got.Guard, want.Guard)
		}
	}
	for dim, vals := range d.Blueprint.GuardEnums {
		for _, r := range Table() {
			if v, ok := r.Guard[dim]; ok && !slices.Contains(vals, v) {
				t.Errorf("%s: guard %s=%s not in enum", r.ID, dim, v)
			}
		}
	}
}

func TestBlueprintTableExhaustive(t *testing.T) {
	d := loadSpec(t)
	n := 0
	for _, c := range allCombos(d) {
		if c.Want == nil {
			continue
		}
		n++
		m, ev := scenario(c.State, c.Event, c.Guard)
		before := snapshot(t, m)
		out, err := Decide(m, ev)
		if err != nil {
			t.Errorf("%s/%s %v: want row %s, got error %v", c.State, c.Event, c.Guard, c.Want.ID, err)
			continue
		}
		if snapshot(t, m) != before {
			t.Errorf("%s: Decide mutated its input", c.Want.ID)
		}
		want := c.Want.To
		switch want {
		case "resume_stage":
			want = m.ResumeStage
		case "same":
			want = c.State
		}
		if out.RowID != c.Want.ID || out.To != want || out.Machine.State != want || out.From != c.State {
			t.Errorf("%s/%s %v: got %s %s->%s, want %s ->%s", c.State, c.Event, c.Guard, out.RowID, out.From, out.To, c.Want.ID, want)
		}
		if !sameEffects(out.Effects, c.Want.Effects) {
			t.Errorf("%s: effects %v, spec %v", c.Want.ID, out.Effects, c.Want.Effects)
		}
	}
	if n < len(d.Blueprint.Table) {
		t.Fatalf("only %d combinations exercised for %d rows", n, len(d.Blueprint.Table))
	}
}

func TestBlueprintTableRejectsUnlistedPairs(t *testing.T) {
	d := loadSpec(t)
	n := 0
	for _, c := range allCombos(d) {
		if c.Want != nil {
			continue
		}
		n++
		m, ev := scenario(c.State, c.Event, c.Guard)
		before := snapshot(t, m)
		out, err := Decide(m, ev)
		if !errors.Is(err, ErrNotApplicable) {
			t.Errorf("%s/%s %v: want ErrNotApplicable, got %v (row %s)", c.State, c.Event, c.Guard, err, out.RowID)
		}
		if snapshot(t, m) != before || out.RowID != "" || out.Machine.State != "" || len(out.Effects) != 0 {
			t.Errorf("%s/%s %v: a rejected event changed state, counters or effects", c.State, c.Event, c.Guard)
		}
	}
	if n < 300 {
		t.Fatalf("only %d unlisted combinations", n)
	}
}

func TestBlueprintTerminalStatesRejectEverything(t *testing.T) {
	d := loadSpec(t)
	for _, st := range d.Blueprint.States.Terminal {
		for _, ev := range d.events() {
			for _, g := range []map[string]string{nil, {"cost": "over", "counter": "at_cap", "rounds": "at_cap"}} {
				m, e := scenario(st, ev, g)
				if _, err := Decide(m, e); !errors.Is(err, ErrNotApplicable) {
					t.Errorf("%s accepted %s: %v", st, ev, err)
				}
			}
		}
	}
}

// Every guard value of a (state, event) maps to at most one spec row, and every
// non-terminal state has an exit and a deadline or bounded-wait note (inv5).
func TestBlueprintTableDeterministicAndLive(t *testing.T) {
	d := loadSpec(t)
	for _, c := range allCombos(d) {
		n := 0
		for _, r := range d.rowsFor(c.State, c.Event) {
			ok := true
			for k, v := range r.Guard {
				if c.Guard[k] != v {
					ok = false
				}
			}
			if ok {
				n++
			}
		}
		if n > 1 {
			t.Errorf("%s/%s %v matches %d rows", c.State, c.Event, c.Guard, n)
		}
	}
	for _, st := range d.Blueprint.States.NonTerminal {
		exits := 0
		for _, r := range Table() {
			if r.To != "same" && slices.Contains(r.From, st) {
				exits++
			}
		}
		if exits == 0 {
			t.Errorf("%s has no exit", st)
		}
		if strings.TrimSpace(Bound(st)) == "" {
			t.Errorf("%s has no deadline or bounded-wait note (inv5)", st)
		}
	}
}

func TestBlueprintNoPlannerOrRescuerSessions(t *testing.T) {
	okRoles := []string{"coder", "reviewer", "ci_watch", "merge"}
	for _, r := range Table() {
		for _, e := range r.Effects {
			low := strings.ToLower(e)
			for _, bad := range []string{"planner", "rescuer", "replan", "fix_step", "integrate", "upgrade", "rereview"} {
				if strings.Contains(low, bad) {
					t.Errorf("%s: effect %q is a removed mechanism", r.ID, e)
				}
			}
			if rest, ok := strings.CutPrefix(e, "create_run:"); ok {
				role, _, _ := strings.Cut(rest, "(")
				if !slices.Contains(okRoles, role) {
					t.Errorf("%s: run role %q", r.ID, role)
				}
			}
		}
	}
}

// No cycle in the table avoids both a counter and an external trigger.
func TestBlueprintNoCycleWithoutCounter(t *testing.T) {
	d := loadSpec(t)
	external := []string{"deadline_passed", "deps_done", "lease_granted", "access_granted", "access_denied", "new_release"} // new_release: a deploy, once per release (D-368)
	edges := map[string][]string{}
	for _, r := range Table() {
		counted := strings.HasPrefix(r.Event, "owner_") || slices.Contains(external, r.Event)
		for _, e := range r.Effects {
			if strings.HasPrefix(e, "inc:") || e == "add_turns" || e == "advance_part" { // advance_part: bounded by the parts of the bundle (D-593)
				counted = true
			}
		}
		if counted || r.To == "resume_stage" || r.To == "same" {
			continue
		}
		for _, f := range r.From {
			edges[f] = append(edges[f], r.To)
		}
	}
	color := map[string]int{}
	var visit func(s string, path []string)
	visit = func(s string, path []string) {
		color[s] = 1
		for _, n := range edges[s] {
			if color[n] == 1 {
				t.Errorf("cycle without a counter: %v -> %s", append(path, s), n)
			} else if color[n] == 0 {
				visit(n, append(path, s))
			}
		}
		color[s] = 2
	}
	for _, s := range d.states() {
		if color[s] == 0 {
			visit(s, nil)
		}
	}
}
