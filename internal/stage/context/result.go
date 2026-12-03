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

// AuthorPrompt is the test plan stage's prompt (D-247).
func AuthorPrompt() string { return prompts.Role("author") }

// reviewerFields are the fields of result.json a reviewer uses; the fields of
// the other roles (commits, acceptance, decision, guidance, ask) are left out
// of its context.md (D-162). The result check validates the file as before.
func reviewerField(name string) bool {
	return map[string]bool{"schema_version": true, "run_id": true, "role": true, "status": true, "findings": true,
		"verdict": true, "pr_body_extra": true, "closed_findings": true, "discoveries": true, "foreman_defect": true, "access": true, "note": true}[name]
}

// fieldLines are the field descriptions of a role's result.json.
func fieldLines(role string) []string {
	var out []string
	for _, l := range resultFieldLines {
		name, _, ok := strings.Cut(strings.TrimPrefix(l, "- `"), "`")
		switch {
		case ok && name == "test_plan" && role != "author": // author-only (D-274)
		case ok && role == "reviewer" && !reviewerField(name):
		default:
			out = append(out, l)
		}
	}
	return out
}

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
	lines = append(lines, fieldLines(in.Role)...)
	if ex, ok := resultExamples[in.Role]; ok {
		lines = append(lines, "", "A valid example (the ids, shas and texts are illustrative; use this run's `run_id` and the acceptance ids and step scope given above):",
			"", "```json", strings.ReplaceAll(ex, resultRunIDPlaceholder, in.RunID), "```")
	}
	return lines
}
