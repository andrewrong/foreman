package blueprint

import (
	"reflect"
	"slices"
	"testing"
)

// The rows generated from the stage list equal the hand-written spec rows,
// effect for effect (D-246). state-machine.yaml stays hand-written.
func TestStageRowsEqualSpecRows(t *testing.T) {
	d := loadSpec(t)
	spec := map[string]specRow{}
	for _, r := range d.Blueprint.Table {
		spec[r.ID] = r
	}
	gen := generatedRows()
	if len(gen) < 24 {
		t.Fatalf("only %d rows generated from the stage list", len(gen))
	}
	for _, g := range gen {
		want, ok := spec[g.ID]
		if !ok {
			t.Errorf("generated row %s is not in the spec table", g.ID)
			continue
		}
		if g.Event != want.Event || !slices.Equal(g.From, want.From) || g.To != want.To || !slices.Equal(g.Effects, want.Effects) {
			t.Errorf("%s: generated %v/%s %v -> %s %v, spec %v/%s %v -> %s %v", g.ID, g.From, g.Event, g.Guard, g.To, g.Effects,
				want.From, want.Event, want.Guard, want.To, want.Effects)
		}
		if len(g.Guard) != len(want.Guard) || (len(want.Guard) > 0 && !reflect.DeepEqual(g.Guard, want.Guard)) {
			t.Errorf("%s: guard %v, spec %v", g.ID, g.Guard, want.Guard)
		}
	}
}

// Every row of the table is either generated from a stage or listed as an
// exception, never both, and IDs are unique.
func TestStageTableHasNoDuplicateRows(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range Table() {
		if seen[r.ID] {
			t.Errorf("row %s appears twice", r.ID)
		}
		seen[r.ID] = true
	}
	for _, r := range exceptionRows() {
		for _, g := range generatedRows() {
			if g.ID == r.ID {
				t.Errorf("row %s is both generated and an exception", r.ID)
			}
		}
	}
}

// next is derived from the order of the list: inserting a stage re-points the ok
// edge of the stage before it and leaves every other row ID where it was.
func TestStageInsertKeepsRowIds(t *testing.T) {
	base := Stages()
	extra := Define(Stage[struct{}, struct{}]{Name: "lint", Model: true, Enter: []string{"start_lint"}})
	at := slices.IndexFunc(base, func(s StageDef) bool { return s.Name == Reviewing })
	longer := slices.Insert(slices.Clone(base), at, extra)
	ids := func(ss []StageDef) (m map[string]Row) {
		m = map[string]Row{}
		for i := range ss {
			for _, r := range rows(ss, i) {
				m[r.ID] = r
			}
		}
		return m
	}
	before, after := ids(base), ids(longer)
	if len(before) != len(after) {
		t.Fatalf("inserting a stage with no edges changed the row count %d -> %d", len(before), len(after))
	}
	for id, r := range before {
		got, ok := after[id]
		if !ok {
			t.Errorf("row %s disappeared", id)
			continue
		}
		if id == "B40" || id == "B41" { // checking's ok edge points at the new stage
			continue
		}
		if !reflect.DeepEqual(got, r) {
			t.Errorf("row %s changed: %v -> %v", id, r, got)
		}
	}
	if got := after["B40"]; got.To != "lint" || !slices.Contains(got.Effects, "start_lint") {
		t.Errorf("checking's ok row after insertion: %+v", got)
	}
}

// A reject edge names the stage that gets the work, the session it resumes and
// whether that stage's counter starts over.
func TestStageRejectEdgeRoutesToTargetSession(t *testing.T) {
	ss := []StageDef{
		Define(Stage[struct{}, struct{}]{Name: "plan", Queued: true, Mode: "plan", CounterKey: "plan_rounds"}),
		Define(Stage[struct{}, struct{}]{Name: "code", Rejects: map[string]Reject{
			"objection": {Target: "plan", Findings: "add_findings:objection", Mode: "plan", ResetsCounter: true},
		}}),
	}
	got := rows(ss, 1)
	if len(got) != 1 {
		t.Fatalf("rows: %+v", got)
	}
	r := got[0]
	want := []string{"add_findings:objection", "set:next_session=plan", "reset:plan_rounds"}
	if r.ID != "code.objection.1" || r.To != Queued || !slices.Equal(r.Effects, want) {
		t.Errorf("reject row %+v, want queued with %v", r, want)
	}
}
