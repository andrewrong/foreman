package model

import (
	"fmt"
	"strings"

	"go.yaml.in/yaml/v3"
)

// GuardrailList builds the H6 list of one project from the text of
// spec/guardrails.yaml (D-311): every base entry without a scope, the entries
// with scope: foreman only when foremanRepo is set (the project is foreman's own
// repository), then the project's own extra globs. Extras never remove a base
// entry.
func GuardrailList(raw []byte, foremanRepo bool, extra []string) ([]Guardrail, error) {
	var doc struct {
		Base []struct {
			ID    string `yaml:"id"`
			Glob  string `yaml:"glob"`
			Scope string `yaml:"scope"`
		} `yaml:"base"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("guardrails.yaml: %w", err)
	}
	if len(doc.Base) == 0 {
		return nil, fmt.Errorf("guardrails.yaml: no base entries")
	}
	var out []Guardrail
	for _, g := range doc.Base {
		if g.ID == "" || g.Glob == "" {
			return nil, fmt.Errorf("guardrails.yaml: entry %q has no id or glob", g.ID)
		}
		switch g.Scope {
		case "":
		case "foreman":
			if !foremanRepo {
				continue
			}
		default:
			return nil, fmt.Errorf("guardrails.yaml: %s has unknown scope %q", g.ID, g.Scope)
		}
		out = append(out, Guardrail{ID: g.ID, Glob: g.Glob})
	}
	for _, g := range extra {
		if g == "" || strings.HasPrefix(g, "/") || strings.Contains(g, "..") {
			return nil, fmt.Errorf("guardrails extra glob %q must be a non-empty repo-relative pattern", g)
		}
		out = append(out, Guardrail{ID: "extra:" + g, Glob: g})
	}
	return out, nil
}
