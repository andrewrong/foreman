package context

import (
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/prompts"
)

// IntakePrompt is the intake role's prompt (prompts/intake.md). Like the other prompts it
// names only files the session can read: context.md, and draft.json and reply.md
// which it writes.
func IntakePrompt() string { return prompts.Role("intake") }

// maxIntakeTurns bounds the conversation shown to a session: the draft holds
// everything earlier turns settled.
const maxIntakeTurns = 30

// RenderIntake returns the context.md of an intake Run (protocol-intake.yaml,
// PI-1): the constitution, how to draft, the draft so far, why the last turn's
// draft.json was refused, the conversation (rebuilt from the database, never
// from a transcript) and the complete description of draft.json and reply.md
// with an example (D-091). Stable content comes first and the run id last.
func RenderIntake(in model.IntakeInput) string {
	var b strings.Builder
	section := func(title string, lines ...string) {
		if len(lines) > 0 {
			fmt.Fprintf(&b, "## %s\n\n%s\n\n", title, strings.Join(lines, "\n"))
		}
	}
	fmt.Fprintf(&b, "# Context for the intake (project %s, draft %s)\n\n", in.Project, in.ReqID)
	if in.Constitution != "" {
		section("Constitution", in.Constitution)
	}
	section("How to draft",
		"- You and the owner are chatting in Telegram. Each owner message is one turn; you answer with `reply.md` and keep the draft up to date in `draft.json`. The draft lives in foremand's database, not in your memory: this file is everything you know.",
		"- Read the code in the repository to see what exists (fill `spec.current` with modules and paths you actually looked at) and to judge `size`. Do not change the repository: whatever you write there is thrown away.",
		"- Decide yourself and go with your recommendation (D-123); never ask the owner to check a fact. Facts you can reach (code, history, readable logs) you find out; a fact you cannot reach is an `unknowns` item, and if it would change the fix, make the outcome hold either way. Say in the reply what you decided, and mark each fact as checked (with its source: file and line, log line, query result) or inferred.",
		"- Ask only what the owner must choose: new or wider access, credentials, database roles or grants; database migrations, deleting or rewriting production data, backfills; pushing main, publishing, writes to external services (broker, paid APIs); spending above the requirement cost hold or a new paid service; dropping or widening the requirement, removing a user-visible feature; changing the constitution, gates, branch protection or privguard rules. Match length to the question: a simple one is one line with your recommendation; a complex one gives the problem, what is true now, the cause, the options with pros and cons, and your recommendation. Telegram shows little, so keep it short. Open questions go in `open_questions`.",
		"- Describe what to change, not how: no file lists as constraints, no implementation steps in `change`. `outcome` items are observable results, each with how it is verified.",
		"- After: only when the owner says this must wait for other requirements, list them in `after` as `[{\"req\":\"R-<project>-<n>\"}]` (same project, at most 8); the requirement then starts only once they are all merged. Leave it out otherwise. `until` may only be `merged`.",
		"- Priority: leave `priority` out unless the owner names one (P0 urgent, P1 high, P2 normal, P3 low); the default is P2.",
		"- Size: `s` means the change is at most about 150 lines and touches one module; fill `single_step` then. Anything bigger is `m`, a whole feature or a risky one is `l`; leave `single_step` out for those. Whatever the size, the requirement is built as one coder session without a planning pass, so write the outcomes so that one session can satisfy all of them. Say which size you chose and why in the reply.",
		"- Set `ready` to true only when nothing is left to ask and the draft is complete. foremand then checks it against the rules below; if it passes, the owner gets a Submit button. You cannot submit; only the owner can.",
		"- Reply in the language the owner writes in. Plain text only, no tables, at most 3500 characters.")
	if in.Draft != "" {
		section("Draft so far (draft.json as foremand accepted it)", "```json", in.Draft, "```")
	} else {
		section("Draft so far", "There is no draft yet: this is the first turn. Write the whole `draft.json` from scratch.")
	}
	var why []string
	for _, p := range in.Problems {
		why = append(why, "- "+p)
	}
	section("Fix this first: why the last draft.json was refused or is not ready", why...)
	turns := in.Turns
	if len(turns) > maxIntakeTurns {
		turns = turns[len(turns)-maxIntakeTurns:]
	}
	var talk []string
	for _, t := range turns {
		who, mark := "Owner", ""
		if t.Speaker == model.SpeakerIntake {
			who = "You"
		}
		if t.New {
			mark = " (new: answer this)"
		}
		talk = append(talk, fmt.Sprintf("[%d] %s%s: %s", t.Seq, who, mark, oneBlock(t.Text)))
	}
	section("Conversation (oldest first)", talk...)
	section("Writing draft.json and reply.md", intakeSection(in)...)
	return b.String()
}

// oneBlock keeps a multi-line message readable under its turn number.
func oneBlock(text string) string {
	return strings.ReplaceAll(strings.TrimSpace(text), "\n", "\n    ")
}

// intakeSection describes draft.json and reply.md: the req_id to copy, the
// fields and their rules, how outcomes are phrased and one valid example.
func intakeSection(in model.IntakeInput) []string {
	lines := []string{
		fmt.Sprintf("This run: `run_id` = `%s`, draft `req_id` = `%s`. Copy the `req_id` into draft.json exactly.", in.RunID, in.ReqID),
		"",
		"Write two files in the run directory, every turn. `reply.md` is the message the owner reads. `draft.json` (JSON object) is the whole draft after this turn. Fields of draft.json:",
		"",
	}
	lines = append(lines, intakeDraftFieldLines...)
	lines = append(lines, "", "`spec` has these fields (a draft may leave some out; a ready draft may not):", "")
	lines = append(lines, intakeSpecFieldLines...)
	lines = append(lines, "", "Each entry of `spec.outcome`:", "")
	lines = append(lines, intakeOutcomeFieldLines...)
	lines = append(lines, "", "An `ears` sentence has exactly one of these five forms (Chinese, with the spaces shown; the text in angle brackets is yours):", "",
		"- 系统应当<响应>",
		"- 当 <触发条件> 时，系统应当<响应>",
		"- 在 <状态> 期间，系统应当<响应>",
		"- 如果 <异常情况>，那么系统应当<响应>",
		"- 在具备 <条件> 的情况下，系统应当<响应>",
		"", "Each entry of `spec.current`:", "")
	lines = append(lines, intakeRefFieldLines...)
	lines = append(lines, "", "Each entry of `spec.unknowns`:", "")
	lines = append(lines, intakeUnknownFieldLines...)
	lines = append(lines, "",
		"When `ready` is true foremand rejects the draft, and the owner gets no Submit button, if `open_questions` is not empty, if a required `spec` field is missing or too long, if an `ears` sentence has none of the forms above, if `verify` is test or command and `sandbox_ok` is not true, if a `verify=command` item needs a build tag, env var or service endpoint the project's local check does not provide (re-express it as `verify=ci` with `verify_detail` naming the CI job, which verifies it on the pull request head), if a `verify=ci` item names no CI job, or if `size` is s and `single_step` is missing, empty, or names an acceptance id that is not in `spec.outcome`. The reasons come back to you in the next turn under \"Fix this first\".",
		"",
		"A valid size s example (the title, goal, modules and ids are illustrative; use this draft's `req_id`):",
		"", "```json", strings.ReplaceAll(intakeExamples["small_ready"], intakeReqIDPlaceholder, in.ReqID), "```")
	return lines
}
