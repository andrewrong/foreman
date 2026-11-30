package api

import (
	"strings"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// validateAsk checks result.ask of a rescuer ask_owner decision against the
// limits of D-134 1. Lengths count characters (runes). Every violation is
// reported; none is repaired by cutting, because the owner reads the text as
// written.
//
// The option ids are the owner_answer values the state machine acts on
// (state-machine guard_enums.answer): an id outside them would leave the
// requirement waiting on an answer no row handles, so only resume, replan,
// drop and, at step scope, drop_step are accepted.
func validateAsk(a *model.OwnerAsk, scope string, bad func(string, ...any)) {
	if a == nil {
		bad("ask required when decision == ask_owner (D-134)")
		return
	}
	if model.CategoryLabel(a.Category) == "" {
		bad("ask.category %q must be one of A-F; a question outside A-F is decided by the session (D-123 2)", a.Category)
	}
	limit := func(name, v string, max int) {
		n := utf8.RuneCountInString(v)
		switch {
		case strings.TrimSpace(v) == "":
			bad("ask.%s is required", name)
		case n > max:
			bad("ask.%s has %d characters, at most %d", name, n, max)
		}
	}
	limit("title", a.Title, model.AskTitleMax)
	limit("situation", a.Situation, model.AskSituationMax)
	if n := len(a.Options); n < 2 || n > 3 {
		bad("ask.options has %d items, want 2 or 3", n)
	}
	seen, recommended := map[string]bool{}, false
	for i, o := range a.Options {
		if !in(o.ID, answerIDs(scope)) {
			bad("ask.options[%d].id %q must be one of %v: the state machine acts on these answers", i, o.ID, answerIDs(scope))
		}
		if seen[o.ID] {
			bad("ask.options[%d].id %q is used twice", i, o.ID)
		}
		seen[o.ID] = true
		recommended = recommended || o.ID == a.Recommended
		limit("options[label]", o.Label, model.AskLabelMax)
		limit("options[effect]", o.Effect, model.AskEffectMax)
	}
	if !recommended {
		bad("ask.recommended %q is not the id of an option", a.Recommended)
	}
	for i, f := range a.Facts {
		if strings.TrimSpace(f.Text) == "" || strings.TrimSpace(f.Source) == "" {
			bad("ask.facts[%d] needs text and source; a statement without a source belongs in inferred", i)
		}
	}
	for i, s := range a.Inferred {
		if strings.TrimSpace(s) == "" {
			bad("ask.inferred[%d] is empty", i)
		}
	}
}

// answerIDs are the option ids a rescuer ask may use at scope.
func answerIDs(scope string) []string {
	if scope == "step" {
		return []string{"resume", "replan", "drop", "drop_step"}
	}
	return []string{"resume", "replan", "drop"}
}
