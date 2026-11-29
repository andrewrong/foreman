package context

import (
	"strings"

	"github.com/andrewrong/foreman/prompts"
)

//go:generate go run ./resultgen

// CoderPrompt and ReviewerPrompt are the prompts of the two session roles
// (prompts/coder.md, prompts/reviewer.md). A session reads only its run
// directory and session repository, so a prompt may name only files that are
// there (context.md) or that the session itself writes (result.json); the field
// description of result.json is part of context.md (D-091).
func CoderPrompt() string { return prompts.Role("coder") }

// ReviewerPrompt: see CoderPrompt.
func ReviewerPrompt() string { return prompts.Role("reviewer") }

// resultSection tells the session who it is and how to write result.json:
// the run_id and role to copy, every field, and one valid example when the
// spec has one for the role. The text comes from protocol-run.yaml PF-RESULT
// through resultdoc_gen.go.
func resultSection(in Input) []string {
	lines := []string{
		"This run: `run_id` = `" + in.RunID + "`, `role` = `" + in.Role + "`. Copy both into result.json exactly.",
		"",
		"Write `result.json` (JSON object) in the run directory when you are done. Fields:",
		"",
	}
	lines = append(lines, resultFieldLines...)
	if ex, ok := resultExamples[in.Role]; ok {
		lines = append(lines, "", "A valid example (the ids, shas and texts are illustrative; use this run's `run_id` and the acceptance ids and step scope given above):",
			"", "```json", strings.ReplaceAll(ex, resultRunIDPlaceholder, in.RunID), "```")
	}
	return lines
}
