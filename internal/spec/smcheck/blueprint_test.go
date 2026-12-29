package smcheck

import (
	"strings"
	"testing"
)

func TestBlueprintTableChecks(t *testing.T) {
	res, err := CheckBlueprint([]byte(readSpec(t, "state-machine.yaml")))
	if err != nil {
		t.Fatal(err)
	}
	t.Log(res.Summary())
	if len(res.Errors) != 0 {
		t.Fatalf("%d errors:\n%s", len(res.Errors), strings.Join(res.Errors, "\n"))
	}
	if res.States != 17 || res.Rows != 100 {
		t.Fatalf("counts changed: %s", res.Summary())
	}
}

func TestBlueprintCheckFindsBrokenSpec(t *testing.T) {
	good := readSpec(t, "state-machine.yaml")
	cases := []struct{ name, old, new, want string }{
		{"duplicate id", "id: B02,", "id: B01,", "duplicate row id"},
		{"undeclared target", "to: rejected,", "to: nowhere,", "undeclared target"},
		{"overlap", "guard: { cost: ok, deps: pending },", "guard: { deps: pending },", "overlap"},
		{"unknown guard value", "guard: { cost: over },", "guard: { cost: huge },", "not in guard_enums"},
	}
	for _, c := range cases {
		if strings.Count(good, c.old) < 1 {
			t.Fatalf("%s: sample text not found", c.name)
		}
		bad := strings.Replace(good, c.old, c.new, 1)
		res, err := CheckBlueprint([]byte(bad))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !strings.Contains(strings.Join(res.Errors, "\n"), c.want) {
			t.Errorf("%s: want an error containing %q, got %v", c.name, c.want, res.Errors)
		}
	}
}

// TestBlueprintChecksSessionStartsGuarded replays the B54 defect (a reviewer
// retry with no cost guard) and its siblings: the checker must name each.
func TestBlueprintChecksSessionStartsGuarded(t *testing.T) {
	good := readSpec(t, "state-machine.yaml")
	cases := []struct{ name, old, new, want string }{
		{"retry without cost guard", "guard: { counter: below, cost: ok },   to: reviewing,", "guard: { counter: below },   to: reviewing,", "B54: starts a session without a cost: ok guard"},
		{"no cost over row", "guard: { counter: below, cost: over }, to: hold_cost,", "guard: { counter: below, cost: over }, to: hold_review,", "B54: no cost: over sibling to hold_cost"},
		{"resume into reviewing", `"set:reason=infra", "set:resume_stage=checking"],`, `"set:reason=infra", "set:resume_stage=reviewing"],`, "B56: set:resume_stage=reviewing"},
		{"counter without cap row", "guard: { counter: at_cap }, to: hold_review,", "guard: { counter: at_cap }, to: reviewing,", "B54: counter bad_result has no at_cap row to an owner hold"},
	}
	for _, c := range cases {
		if strings.Count(good, c.old) != 1 {
			t.Fatalf("%s: sample text found %d times", c.name, strings.Count(good, c.old))
		}
		res, err := CheckBlueprint([]byte(strings.Replace(good, c.old, c.new, 1)))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !strings.Contains(strings.Join(res.Errors, "\n"), c.want) {
			t.Errorf("%s: want an error containing %q, got %v", c.name, c.want, res.Errors)
		}
	}
}
