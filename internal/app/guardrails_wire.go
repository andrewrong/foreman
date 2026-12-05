package app

import (
	"fmt"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/spec/model"
	specfiles "github.com/andrewrong/foreman/spec"
)

// ProjectGuardrails is the H6 list of one project (D-063, D-311): the base of
// the embedded spec/guardrails.yaml plus the project's [guardrails] extra.
func ProjectGuardrails(p schema.Project) ([]model.Guardrail, error) {
	g, err := model.GuardrailList(specfiles.GuardrailsYAML(), p.Guardrails.ForemanRepo, p.Guardrails.Extra)
	if err != nil {
		return nil, fmt.Errorf("config/%s/%s.toml [guardrails]: %w", schema.ProjectsDir, p.Name, err)
	}
	return g, nil
}
