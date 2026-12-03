// Package context renders context.md, the foremand-to-session input file
// (protocol-run.yaml PF-CTX). Stable content comes first (constitution,
// language rules, spec) and varying content last, so consecutive sessions of
// one requirement hit the prompt cache.
//
// The package is also the one place stage code shared by several stages lives
// (MD-11): the session machinery of the code and review stages (Env, Request,
// Result), the L1 reading used by the integrate and merge stages (ReadL1) and
// the go test output parser used by check and L1.
package context

import (
	"fmt"
	"strings"
)

// MaxLogLines is the longest log tail rendered under "previous failure".
const MaxLogLines = 80

// Acc is one acceptance item.
type Acc struct{ ID, EARS string }

// StepAcc is one acceptance item of the current step with how it is verified
// (E-ACC.verify and verify_detail, in full).
type StepAcc struct{ ID, EARS, Verify, VerifyDetail string }

// StepLine is one line about another step of the requirement.
type StepLine struct{ ID, Type, Goal, State string }

// Attempt is an earlier coder Run of the step (D-111).
type Attempt struct{ Outcome, Note string }

// Failure is the open kind=check finding of the previous attempt (ACR-01).
type Failure struct {
	FailingTests []string
	LogTail      string   // already redacted by the caller
	Repeats      []string // refusals the requirement already had before, restated (D-160)
}

// FindingLine is one open finding.
type FindingLine struct {
	ID, Severity, Location, Problem, CloseWhen string
}

// PlanItem is the author's tests for one checklist item (D-247).
type PlanItem struct {
	Item  string
	Tests []PlanTest
}

// PlanTest is one committed test: its name, its file and what it asserts.
type PlanTest struct{ Name, File, Asserts string }

// Input is everything a context.md is rendered from. The scheduler fills it
// from the database; the renderer reads nothing else.
type Input struct {
	RunID        string // this session's run id, to be copied into result.json (D-091); it varies per Run, so it is only in the last section
	Role         string // coder|diagnoser|reviewer
	Constitution string
	Goal         string
	Outcome      []Acc
	Boundaries   []string
	Change       []string // spec.change of the whole requirement; coder only (D-182)

	StepID         string
	StepGoal       string
	StepAcceptance []StepAcc

	Others       []StepLine
	Discoveries  []string   // coder only
	LastFailure  *Failure   // coder only
	Attempts     []Attempt  // coder only: earlier coder Runs of the step, newest first
	TestPlan     []PlanItem // the author's committed tests per checklist item; coder only (D-247)
	Guidance     string     // guidance injected into the next Run; coder only
	Hint         string     // the previous Run of the step went silent and was ended (D-141 2); both roles
	OpenFindings []FindingLine
	Resources    []string // access.yaml context_pack_section
	Files        []string // relevant paths, listed by the program
	Rules        []string // language profile short rules, one markdown block per language, sorted
	// ProjectRules are the project files named by coder.context_files, rendered
	// verbatim (D-224); coder only.
	ProjectRules []string
	// TestCommands are the project's own test (L0) commands, one shell line
	// each; author only (D-279): the author runs them on its red tests.
	TestCommands []string
	Headroom     []string // touched-package line headroom (ACR-27)

	// Diff is the reviewer's diff since last_reviewed_sha.
	Diff string
	// The rest of the review packet (D-155, D-162): the stat, what the checks
	// proved, and, when the diff was cut, the files it leaves out.
	Stat, Checks string
	Truncated    bool
	Omitted      []Omitted
	Range        string // base...head the diff was taken between
}

// Render returns context.md. The reviewer gets the reduced form of
// role_overrides.reviewer: constitution, goal, outcome and boundaries, the step's
// acceptance, the diff and the open findings; nothing the coder wrote (ACR-15).
// Boundaries are the requirement's, not the coder's, so the reviewer sees them (D-111).
func Render(in Input) string {
	var b strings.Builder
	section := func(title string, lines ...string) {
		if len(lines) == 0 {
			return
		}
		fmt.Fprintf(&b, "## %s\n\n%s\n\n", title, strings.Join(lines, "\n"))
	}
	fmt.Fprintf(&b, "# Context for %s (%s)\n\n", in.StepID, in.Role)
	if in.Constitution != "" {
		section("Constitution", in.Constitution)
	}
	reviewer := in.Role == "reviewer"
	section("Project test command", testCommandLines(in)...)
	if !reviewer {
		section("Language rules", in.Rules...)
		section("Project rules — read before creating packages or adding imports", in.ProjectRules...)
	}
	req := []string{"Goal: " + in.Goal}
	for _, a := range in.Outcome {
		req = append(req, fmt.Sprintf("- %s: %s", a.ID, a.EARS))
	}
	if len(in.Boundaries) > 0 {
		req = append(req, "Boundaries:")
		req = append(req, bullets(in.Boundaries)...)
	}
	if len(in.Change) > 0 && !reviewer {
		req = append(req, "Change:")
		req = append(req, bullets(in.Change)...)
		if len(in.Others) > 0 {
			req = append(req, "The change list covers the whole requirement; you do only the current step "+in.StepID+" and leave the other steps to their own sessions.")
		}
	}
	section("Requirement", req...)

	step := []string{"Goal: " + in.StepGoal, "Acceptance:"}
	for _, a := range in.StepAcceptance {
		step = append(step, fmt.Sprintf("- %s: %s", a.ID, a.EARS))
		if !reviewer && (a.Verify != "" || a.VerifyDetail != "") {
			step = append(step, fmt.Sprintf("  verify (%s): %s", a.Verify, a.VerifyDetail))
		}
	}
	section("Current step "+in.StepID, step...)

	if in.Hint != "" {
		section("About the previous attempt", in.Hint+". Commits already on the session branch are kept. Avoid whatever made it hang.")
	}

	if !reviewer {
		var lines []string
		for _, o := range in.Others {
			lines = append(lines, fmt.Sprintf("- %s [%s, %s]: %s", o.ID, o.Type, o.State, o.Goal))
		}
		section("Other steps", lines...)
		section("Test plan", testPlanLines(in.TestPlan)...)
		section("Discoveries and answered unknowns", bullets(in.Discoveries)...)
		if in.Guidance != "" {
			section("Guidance", in.Guidance)
		}
		if f := in.LastFailure; f != nil {
			lines := []string{"Failing tests: " + strings.Join(f.FailingTests, ", "), "", "```", tail(f.LogTail, MaxLogLines), "```"}
			if len(f.Repeats) > 0 {
				lines = append(lines, "", "Refused again, do not repeat these:")
				lines = append(lines, f.Repeats...)
			}
			section("Previous failure", lines...)
		}
		var prev []string
		for _, a := range in.Attempts {
			prev = append(prev, fmt.Sprintf("- outcome %s: %s", a.Outcome, clipRunes(strings.TrimSpace(a.Note), 500)))
		}
		section("Previous attempts", prev...)
	}
	var open []string
	for _, f := range in.OpenFindings {
		open = append(open, fmt.Sprintf("- %s [%s] %s: %s (close when: %s)", f.ID, f.Severity, f.Location, f.Problem, f.CloseWhen))
	}
	section("Open findings", open...)
	if reviewer {
		reviewPacket(section, in)
		section("Writing result.json", resultSection(in)...)
		return b.String()
	}
	section("Available resources", bullets(in.Resources)...)
	section("Relevant files", bullets(in.Files)...)
	section("Package headroom (C-03)", bullets(in.Headroom)...)
	section("Writing result.json", resultSection(in)...)
	return b.String()
}

// testCommandLines tells the author which commands to run on its red tests (D-279).
func testCommandLines(in Input) []string {
	cmds := in.TestCommands
	if in.Role != "author" || len(cmds) == 0 {
		return nil
	}
	lines := []string{"Run these on the tests you wrote, in the session repository, before you finish; they must fail for the right reason (the behaviour is missing), not for a typo or a bad import:"}
	for _, c := range cmds {
		lines = append(lines, "- `"+c+"`")
	}
	return lines
}

// testPlanLines says which tests already exist for each checklist item. They are
// committed on the branch you work on and were checked to fail; the coder makes
// them pass by writing production code.
func testPlanLines(plan []PlanItem) []string {
	if len(plan) == 0 {
		return nil
	}
	lines := []string{"The tests for the checklist are already written, committed on your branch and checked to fail. " +
		"Write the production code that makes them pass; do not modify, delete or skip these test files. " +
		"Never edit them: the check rejects any change to a test file. If a test is wrong or cannot be satisfied, do not edit it and commit no production code for it: " +
		"finish with result status \"objection\" and a note naming the test and why; the test author then revises the tests."}
	for _, it := range plan {
		lines = append(lines, "- "+it.Item+":")
		for _, t := range it.Tests {
			lines = append(lines, fmt.Sprintf("  - %s (%s): %s", t.Name, t.File, t.Asserts))
		}
	}
	return lines
}

func bullets(items []string) []string {
	out := make([]string, 0, len(items))
	for _, s := range items {
		out = append(out, "- "+s)
	}
	return out
}

// tail keeps the last n lines of s.
func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// clipRunes cuts s to at most n runes: a failed Run's note carries the tail of
// the session's output (D-200), which the next brief must not repeat whole.
func clipRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}
