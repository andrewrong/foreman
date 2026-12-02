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
	if res.States != 16 || res.Rows != 71 {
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
