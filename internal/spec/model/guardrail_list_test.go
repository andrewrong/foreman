package model_test

import (
	"slices"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/spec"
)

func guardrailIDs(g []model.Guardrail) []string {
	var out []string
	for _, x := range g {
		out = append(out, x.ID)
	}
	return out
}

// test:guardrail-list-from-spec: the embedded spec/guardrails.yaml gives every
// project the unscoped base entries, foreman's own repo also the foreman-scoped
// ones, and a project's extra globs are appended and match.
func TestGuardrailListFromSpec(t *testing.T) {
	t.Parallel()
	other, err := model.GuardrailList(spec.GuardrailsYAML(), false, []string{"cmd/**", "Dockerfile*"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"G-01", "G-05", "G-10"} {
		if !slices.Contains(guardrailIDs(other), want) {
			t.Errorf("managed project lacks base %s: %v", want, guardrailIDs(other))
		}
	}
	for _, not := range []string{"G-06", "G-07", "G-08", "G-09"} {
		if slices.Contains(guardrailIDs(other), not) {
			t.Errorf("managed project got foreman-scoped %s", not)
		}
	}
	if h := model.Hits(other, []string{"cmd/x/main.go", "Dockerfile.dev", "README.md"}); len(h) != 2 {
		t.Errorf("extra globs hits = %v, want 2", h)
	}
	if h := model.Hits(other, []string{"internal/pipeline/state/x.go"}); len(h) != 0 {
		t.Errorf("foreman-scoped glob hit a managed project: %v", h)
	}
	self, err := model.GuardrailList(spec.GuardrailsYAML(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if h := model.Hits(self, []string{"internal/pipeline/state/x.go"}); len(h) != 1 {
		t.Errorf("foreman repo does not get G-06: %v", h)
	}
	if _, err := model.GuardrailList(spec.GuardrailsYAML(), false, []string{""}); err == nil {
		t.Error("empty extra glob accepted")
	}
}
