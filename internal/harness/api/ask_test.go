package api

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

func goodOwnerAsk() model.OwnerAsk {
	return model.OwnerAsk{
		Category: "B", Title: "Run the backfill?", Situation: "The new column is empty for old rows.",
		Options: []model.AskOption{
			{ID: "resume", Label: "Run it", Effect: "Backfills 40k rows once; the step continues."},
			{ID: "drop", Label: "Drop it", Effect: "The requirement ends."},
		},
		Recommended: "resume",
		Facts:       []model.AskFact{{Text: "40k rows lack the value", Source: "query: SELECT count(*) ..."}},
		Inferred:    []string{"the backfill is idempotent"},
	}
}

func askResult(t *testing.T, scope string, mutate func(*model.OwnerAsk)) (*Result, error) {
	t.Helper()
	a := goodOwnerAsk()
	if mutate != nil {
		mutate(&a)
	}
	raw, err := json.Marshal(map[string]any{"schema_version": 1, "run_id": "R/r1", "role": "rescuer", "status": "ok",
		"decision": "ask_owner", "ask": a})
	if err != nil {
		t.Fatal(err)
	}
	return ValidateResult(raw, ResultContext{RunID: "R/r1", Role: RoleRescuer, Scope: scope})
}

// test:ask-owner-needs-category (D-134 1): ask_owner without a valid
// structured ask is a bad_result, and an accepted ask reaches the caller
// unchanged.
func TestAskOwnerNeedsCategory(t *testing.T) {
	res, err := askResult(t, "requirement", nil)
	if err != nil || res.Ask == nil || res.Ask.Category != "B" || res.Ask.Options[0].Effect == "" {
		t.Fatalf("valid ask refused or lost: %+v, %v", res, err)
	}
	if _, err := askResult(t, "step", func(a *model.OwnerAsk) { a.Options[1].ID = "drop_step" }); err != nil {
		t.Fatalf("drop_step option at step scope refused: %v", err)
	}

	step := ResultContext{RunID: "R/r1", Role: RoleRescuer, Scope: "step"}
	wantProblem(t, `{"schema_version":1,"run_id":"R/r1","role":"rescuer","status":"ok","decision":"ask_owner","note":"n"}`, step, "ask required")

	long := func(n int) string { return strings.Repeat("字", n) } // runes, not bytes
	for name, c := range map[string]struct {
		mutate func(*model.OwnerAsk)
		want   string
	}{
		"no category":        {func(a *model.OwnerAsk) { a.Category = "" }, "ask.category"},
		"category outside":   {func(a *model.OwnerAsk) { a.Category = "G" }, "ask.category"},
		"lowercase category": {func(a *model.OwnerAsk) { a.Category = "b" }, "ask.category"},
		"title 61":           {func(a *model.OwnerAsk) { a.Title = long(61) }, "ask.title has 61"},
		"situation 301":      {func(a *model.OwnerAsk) { a.Situation = long(301) }, "ask.situation has 301"},
		"label 21":           {func(a *model.OwnerAsk) { a.Options[0].Label = long(21) }, "label"},
		"effect 121":         {func(a *model.OwnerAsk) { a.Options[0].Effect = long(121) }, "effect"},
		"one option":         {func(a *model.OwnerAsk) { a.Options = a.Options[:1] }, "2 or 3"},
		"four options": {func(a *model.OwnerAsk) {
			a.Options = append(a.Options, model.AskOption{ID: "replan", Label: "l", Effect: "e"}, model.AskOption{ID: "grant", Label: "l", Effect: "e"})
		}, "2 or 3"},
		"recommended unknown": {func(a *model.OwnerAsk) { a.Recommended = "other" }, "ask.recommended"},
		"option id no row":    {func(a *model.OwnerAsk) { a.Options[0].ID, a.Recommended = "approve", "approve" }, "state machine"},
		"fact without source": {func(a *model.OwnerAsk) { a.Facts[0].Source = "" }, "ask.facts[0]"},
		"empty title":         {func(a *model.OwnerAsk) { a.Title = " " }, "ask.title is required"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := askResult(t, "requirement", c.mutate)
			var ve *ValidationError
			if err == nil || !errors.As(err, &ve) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want a problem containing %q", err, c.want)
			}
		})
	}
	// Exactly at the limits is fine, counted in characters.
	if _, err := askResult(t, "requirement", func(a *model.OwnerAsk) {
		a.Title, a.Situation = long(60), long(300)
		a.Options[0].Label, a.Options[0].Effect = long(20), long(120)
	}); err != nil {
		t.Fatalf("limits are inclusive: %v", err)
	}
}

// test:rescuer-cannot-drop-requirement (D-134 2): a requirement-scope rescuer
// that answers drop_requirement gets a bad_result; the way to give a
// requirement up is ask_owner with category E.
func TestRescuerCannotDropRequirement(t *testing.T) {
	req := ResultContext{RunID: "R/r1", Role: RoleRescuer, Scope: "requirement"}
	wantProblem(t, `{"schema_version":1,"run_id":"R/r1","role":"rescuer","status":"ok","decision":"drop_requirement"}`, req, "drop_requirement is not allowed")
	if _, err := askResult(t, "requirement", func(a *model.OwnerAsk) { a.Category = "E" }); err != nil {
		t.Fatalf("ask_owner with category E refused: %v", err)
	}
}
