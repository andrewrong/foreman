package context

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/prompts"
)

// RescuerPrompt is the rescuer's role prompt (prompts/rescuer.md).
func RescuerPrompt() string { return prompts.Role("rescuer") }

// MaxRescuerTokens is the limit of the rescuer's context.md (PF-CTX
// role_overrides.rescuer). Tokens are estimated at four bytes each.
const MaxRescuerTokens = 12000

// maxNotebookLine is the longest line of the notebook, in characters.
const maxNotebookLine = 300

// rescueCaps are the line caps of the lists of the notebook before it is
// shrunk to fit MaxRescuerTokens.
type rescueCaps struct {
	outcome, boundaries, steps, rescues, runs, findings, tests, logTail, counters, triggers int
}

func baseRescueCaps() rescueCaps {
	return rescueCaps{outcome: 30, boundaries: 20, steps: 40, rescues: 10, runs: 30, findings: 20, tests: 20, logTail: MaxLogLines, counters: 30, triggers: 10}
}

// shrink divides every cap by div, keeping a few lines of each list.
func (c rescueCaps) shrink(div int) rescueCaps {
	f := func(n int) int { return max(n/div, 3) }
	return rescueCaps{f(c.outcome), f(c.boundaries), f(c.steps), f(c.rescues), f(c.runs), f(c.findings), f(c.tests), f(c.logTail), f(c.counters), f(c.triggers)}
}

// RenderRescuer returns the context.md of a rescuer Run: the requirement
// notebook of four fixed sections that the program assembled (D-112), then how
// to write result.json. Nothing in it is written by a model except the notes of
// ended coder Runs, each cut to 200 characters. A list that exceeds its cap
// keeps the newest entries and says how many it left out; if the whole is
// still longer than MaxRescuerTokens the caps are halved until it fits.
func RenderRescuer(in model.RescueInput) string {
	out := ""
	for div := 1; div <= 16; div *= 2 {
		if out = renderRescuer(in, baseRescueCaps().shrink(div)); len(out)/4 <= MaxRescuerTokens {
			break
		}
	}
	return out
}

func renderRescuer(in model.RescueInput, c rescueCaps) string {
	var b strings.Builder
	section := func(title string, parts ...[]string) {
		fmt.Fprintf(&b, "## %s\n\n", title)
		for _, p := range parts {
			if len(p) > 0 {
				b.WriteString(strings.Join(p, "\n") + "\n\n")
			}
		}
	}
	where := "requirement " + strings.Join(strings.Fields(in.Title), " ")
	if in.Scope == "step" {
		where = "step " + in.StepID
	}
	fmt.Fprintf(&b, "# Notebook for the rescuer (%s)\n\n", where)
	section("1. Goal and constraints",
		[]string{"Goal: " + oneLine(in.Goal)},
		capList(c.outcome, "Outcome:", lines(in.Outcome, func(a model.Acceptance) string { return fmt.Sprintf("- %s: %s", a.ID, a.EARS) })),
		capList(c.boundaries, "Boundaries:", lines(in.Boundaries, func(s string) string { return "- " + s })),
		capList(c.outcome, "Acceptance of the step under rescue:", lines(in.StepAcceptance, func(a model.Acceptance) string { return fmt.Sprintf("- %s: %s", a.ID, a.EARS) })))
	section("2. Key decisions",
		capList(c.steps, "Steps of the plan:", lines(in.Steps, func(s model.RescueStep) string { return fmt.Sprintf("- %s: %s", s.ID, s.Goal) })),
		capList(c.rescues, "Earlier rescues of this requirement:", lines(in.Rescues, func(r model.RescueRunLine) string {
			return fmt.Sprintf("- %s (%s): %s", r.ID, where2(r), orDash(r.Note, r.Outcome))
		})))
	section("3. Roads ruled out",
		capList(c.runs, "Ended coder and reviewer Runs:", lines(in.Runs, func(r model.RescueRunLine) string {
			return fmt.Sprintf("- %s %s on %s [%s, %s]: %s", r.ID, r.Role, r.StepID, r.Model, r.Outcome, orDash(clipLine(r.Note, 200), "no note"))
		})),
		capList(c.findings, "Open blocking findings:", lines(in.Findings, func(f model.RescueFinding) string {
			return fmt.Sprintf("- %s at %s: %s", f.ID, f.Location, f.Problem)
		})),
		failureLines(in.Failure, c),
		capList(c.tests, "All check failures of this requirement (same signature twice means the cause is not in the code):",
			lines(in.History, func(f model.RescueFailureLine) string {
				return fmt.Sprintf("- %s on %s: %s", f.ID, f.StepID, f.Signature)
			})))
	section("4. Current state",
		capList(c.steps, "Steps:", lines(in.Steps, func(s model.RescueStep) string {
			return fmt.Sprintf("- %s [%s]: %s/%s/%s", s.ID, s.Type, s.State, s.Stage, orDash(s.Reason, "-"))
		})),
		capList(c.counters, "Counters:", lines(in.Counters, func(k model.RescueCounter) string {
			return fmt.Sprintf("- %s %s: %d of %d", k.Scope, k.Name, k.Value, k.Cap)
		})),
		capList(c.triggers, "Why this rescue was asked for:", lines(in.Triggers, func(s string) string { return "- " + s })))
	section("Writing result.json", rescueResultLines(in))
	return b.String()
}

// failureLines renders the latest check failure: the failing tests and the
// last lines of the log.
func failureLines(f *model.RescueFailure, c rescueCaps) []string {
	if f == nil {
		return nil
	}
	out := []string{"Latest check failure (step " + f.StepID + "):"}
	out = append(out, capList(c.tests, "Failing tests:", lines(f.FailingTests, func(s string) string { return "- " + s }))...)
	tail := strings.Split(f.LogTail, "\n")
	if len(tail) > c.logTail {
		tail = tail[len(tail)-c.logTail:]
	}
	out = append(out, "Log tail:", "```")
	for _, l := range tail {
		out = append(out, clipLine(l, maxNotebookLine))
	}
	return append(out, "```")
}

func lines[T any](items []T, f func(T) string) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = clipLine(oneLine(f(it)), maxNotebookLine)
	}
	return out
}

// capList puts a title over the newest max entries of lines and says how many
// older ones it left out; no entries, no output.
func capList(max int, title string, lines []string) []string {
	if len(lines) == 0 {
		return nil
	}
	out := []string{title}
	if len(lines) > max {
		out = append(out, fmt.Sprintf("- (%d earlier entries omitted)", len(lines)-max))
		lines = lines[len(lines)-max:]
	}
	return append(out, lines...)
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func clipLine(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

func orDash(s, alt string) string {
	if s == "" {
		return alt
	}
	return s
}

func where2(r model.RescueRunLine) string {
	if r.StepID == "" {
		return "requirement"
	}
	return r.StepID
}

// rescueResultLines tells the session how to answer: the run id and scope to
// copy, the decisions it may take and one valid example.
func rescueResultLines(in model.RescueInput) []string {
	decisions := "`retry`, `drop_step`, `replan` or `ask_owner`"
	if in.Scope != "step" {
		decisions = "`retry`, `replan` or `ask_owner` (a requirement is never dropped by you: ask the owner with category E)"
	}
	return []string{
		fmt.Sprintf("This run: `run_id` = `%s`, `role` = `rescuer`, scope = %s. Copy run_id and role into result.json exactly.", in.RunID, in.Scope),
		"",
		"Write `result.json` (JSON object) in the run directory when you are done. Fields:",
		"",
		"- `schema_version` (int; required): 1",
		"- `run_id` (string; required), `role` (string; required): as above",
		"- `status` (string; required): `ok`",
		"- `decision` (string; required): one of " + decisions,
		"- `guidance` (string; required for `retry`, at most 1000 characters): what the next coder session must do differently; it is shown to that session",
		"- `note` (string; optional, at most 500 characters): why, for the owner",
		"- `ask` (object; required for `ask_owner`): `category` (A permissions, B data, C irreversible or external, D cost, E scope, F guardrails; a question outside A-F is yours to decide), `title` (at most 60 characters), `situation` (at most 300), `options` (2-3 items of `id` (one of `resume` = continue the work as it is or with your changes, `replan` = ask the planner for a new plan, `drop` = end the requirement; at step scope also `drop_step` = give up this step), `label` at most 20, `effect` at most 120: what happens after the choice and what it costs), `recommended` (an option id), `facts` (`{text, source}`: code location, log line or query; no source means it goes to `inferred`), `inferred` (list of strings)",
		"",
		"Meaning: `retry` runs the work again with your guidance and one more round of the exhausted limits; `replan` asks the planner for a new plan; `ask_owner` hands the question to the owner; `drop_step` gives a step up.",
		"",
		"A valid example:",
		"",
		"```json",
		fmt.Sprintf("{\"schema_version\": 1, \"run_id\": %q, \"role\": \"rescuer\", \"status\": \"ok\", \"decision\": \"retry\", \"guidance\": \"Fix the nil map in Merge before touching the tests.\"}", in.RunID),
		"```",
	}
}
