// Package spec embeds the spec files the daemon reads at run time: today only
// guardrails.yaml, the H6 path list (D-063). The rest of spec/ is read by tests
// and tools from the repository, never by foremand.
package spec

import _ "embed"

//go:embed guardrails.yaml
var guardrailsYAML []byte

// GuardrailsYAML is the text of spec/guardrails.yaml as built into the binary.
func GuardrailsYAML() []byte { return guardrailsYAML }
