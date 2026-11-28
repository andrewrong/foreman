package context

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// PlannerPrompt is the planner's role prompt. Like the other prompts it names
// only files the session can read: context.md, and plan.json which it writes.
const PlannerPrompt = "You are the planner of one requirement. Read context.md in the run directory, read the session " +
	"repository as far as you need to size the work (do not change it), and write plan.json in the run directory as the " +
	"\"Writing plan.json\" section of context.md describes.\n"

// RenderPlanner returns the context.md of a planner Run (protocol-plan.yaml
// input_to_planner): the constitution, the whole Spec, every step with its
// state, the reasons a plan is wanted, the modules touches may name and the
// complete description of plan.json with an example (D-091). Stable content
// comes first and the per-Run run id last.
func RenderPlanner(in model.PlanInput) string {
	var b strings.Builder
	section := func(title string, lines ...string) {
		if len(lines) > 0 {
			fmt.Fprintf(&b, "## %s\n\n%s\n\n", title, strings.Join(lines, "\n"))
		}
	}
	fmt.Fprintf(&b, "# Context for the planner (%s)\n\n", in.Spec.Title)
	if in.Constitution != "" {
		section("Constitution", in.Constitution)
	}
	spec, _ := json.MarshalIndent(in.Spec, "", "  ")
	section(fmt.Sprintf("Spec (spec_version %d)", in.SpecVersion), "```json", string(spec), "```")
	section("Modules", "`touches` may only name these modules: "+strings.Join(in.Modules, ", "))
	section("How to plan",
		"- A step is one coder session: one small change that a reviewer can judge on its own, with tests. Prefer 2 to 5 steps; split by behaviour, not by file.",
		"- Steps of a requirement run one after another. `depends_on` orders them; a step starts after every step it depends on is done and merged.",
		"- Every outcome id of the Spec must be named in the `acceptance` of at least one step, or be covered by a done step.",
		"- You create steps of type build, find_cause or fix only. The integration step (pull request, CI, merge) is created by foremand after all steps are done; it is not listed below and must not appear in the plan.",
		"- Do not write code and do not change the repository; the session repository is there to be read.")
	var steps []string
	for _, s := range in.Steps {
		if s.Type == "integrate" {
			continue
		}
		merged := ""
		if s.Merged {
			merged = ", merged"
		}
		steps = append(steps, fmt.Sprintf("- %s [%s, %s%s]: %s (acceptance: %s; depends_on: %s; touches: %s)", s.ID, s.Type, s.State, merged,
			s.Goal, strings.Join(s.Acceptance, ", "), strings.Join(s.DependsOn, ", "), strings.Join(s.Touches, ", ")))
	}
	if len(steps) == 0 {
		steps = []string{"There are no steps yet: this is the first plan, so every entry of `steps` has op `add`."}
	}
	section("Current steps", steps...)
	var why []string
	for _, t := range in.Triggers {
		why = append(why, "- "+t)
	}
	section("Why a plan is wanted", why...)
	section("Writing plan.json", planSection(in)...)
	return b.String()
}

// planSection describes plan.json: the run id and base version to copy, the
// fields, the rules and one valid example.
func planSection(in model.PlanInput) []string {
	lines := []string{
		fmt.Sprintf("This run: `run_id` = `%s`, `base_spec_version` = `%d`. Copy both into plan.json exactly.", in.RunID, in.SpecVersion),
		"",
		"Write `plan.json` (JSON object) in the run directory when you are done. Fields of the object:",
		"",
	}
	lines = append(lines, planFieldLines...)
	lines = append(lines, "", "Each entry of `steps` has these fields:", "")
	lines = append(lines, planStepFieldLines...)
	lines = append(lines, "", "foremand rejects the whole plan when one of these rules is broken:", "")
	lines = append(lines, planRuleLines...)
	name := "initial_split"
	if len(in.Steps) > 0 {
		name = "replan_after_conflict"
	}
	lines = append(lines, "", "A valid example (the ids, goals and modules are illustrative; use this run's `run_id` and `base_spec_version`, and the acceptance ids, step ids and modules given above):",
		"", "```json", strings.ReplaceAll(planExamples[name], planRunIDPlaceholder, in.RunID), "```")
	return lines
}

// planRunIDPlaceholder stands for the run id inside planExamples.
const planRunIDPlaceholder = resultRunIDPlaceholder
