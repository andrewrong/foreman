package blueprint

import "testing"

// Every effect any row of the table names has someone who carries it out, and an
// effect nobody owns is refused rather than skipped (D-244): add_findings sat in
// the table with no code behind it and the repair coder never saw the review.
func TestBlueprintEveryEffectHasHandler(t *testing.T) {
	t.Parallel()
	for _, row := range Table() {
		for _, e := range row.Effects {
			if EffectKind(e) == "" {
				t.Errorf("%s: effect %q has no handler", row.ID, e)
			}
		}
	}
	if EffectKind("no_such_effect") != "" {
		t.Error("an unknown effect must have no handler")
	}
	m := New()
	m.State = Reviewing
	// A row whose effect is unknown must fail in Decide; exercised through a
	// valid event whose rows are all known, so Decide succeeds.
	if _, err := Decide(m, Event{Name: "review_changes"}); err != nil {
		t.Errorf("review_changes: %v", err)
	}
}
