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

	"github.com/andrewrong/foreman/internal/spec/model"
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

// Prereq is a merged prerequisite of the requirement and its merge commit (D-512).
type Prereq struct{ ID, SHA string }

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

// Bug is spec.bug of a bug requirement (D-358): what was observed (with its
// log excerpt), what was expected, how to reproduce, the known cause.
type Bug struct {
	Observed, Expected string
	Repro              []string
	Cause              string
}

// bugLines renders spec.bug for the Requirement section (D-358).
func bugLines(b *Bug, reviewer bool) []string {
	if b == nil || reviewer {
		return nil
	}
	out := []string{"Bug:", b.Observed, "Expected: " + b.Expected}
	if len(b.Repro) > 0 {
		out = append(out, "Repro:")
		out = append(out, bullets(b.Repro)...)
	}
	if b.Cause != "" {
		out = append(out, "Cause: "+b.Cause)
	}
	return out
}

// Input is everything a context.md is rendered from. The scheduler fills it
// from the database; the renderer reads nothing else.
type Input struct {
	RunID        string // this session's run id, to be copied into result.json (D-091); it varies per Run, so it is only in the last section
	Role         string // coder|diagnoser|reviewer
	Constitution string
	Goal         string
	Outcome      []Acc
	Boundaries   []string
	Change       []string // spec.change of the whole requirement; both roles (D-182, D-632)
	Bug          *Bug     // spec.bug of a bug requirement; coder only (D-358)

	StepID         string
	StepGoal       string
	StepAcceptance []StepAcc

	Others       []StepLine
	Discoveries  []string  // coder only
	LastFailure  *Failure  // coder only
	Attempts     []Attempt // coder only: earlier coder Runs of the step, newest first
	Prereqs      []Prereq  // merged `after` prerequisites; coder only (D-512)
	Guidance     string    // guidance injected into the next Run; coder and reviewer (D-594)
	Hint         string    // the previous Run of the step went silent and was ended (D-141 2); both roles
	TestTime     string    // the latest check's tests ran much slower than usual (D-695); both roles
	OpenFindings []FindingLine
	Resources    []string // access.yaml context_pack_section
	Files        []string // relevant paths, listed by the program
	Rules        []string // language profile short rules, one markdown block per language, sorted
	// ProjectRules are the project files named by coder.context_files, rendered
	// verbatim (D-224); coder only.
	ProjectRules []string
	Headroom     []string // touched-package line headroom (ACR-27)
	// Handoff is set on the first session of a repair round (D-301); coder only.
	Handoff *Handoff

	// Diff is the reviewer's diff since last_reviewed_sha.
	Diff string
	// The rest of the review packet (D-155, D-162): the stat, what the checks
	// proved, and, when the diff was cut, the files it leaves out.
	Stat, Checks string
	Truncated    bool
	Omitted      []Omitted
	Range        string // base...head the diff was taken between
	// Uncovered are the acceptance items no covers test of the history names
	// (D-294); reviewer only.
	Uncovered []string
	// Guarded are the changed files of the review packet that match a guardrail
	// glob (D-555); reviewer only.
	Guarded []string
	// Inputs are the real samples of external input the requirement carries and
	// Assumptions what its window did not verify (D-522); both roles.
	Inputs      []InputRef
	Assumptions []string
	// Design are the design files of a frontend requirement (D-524) and Shell
	// the headless browser a session can render a page with (D-712); Shell is
	// empty when none is configured.
	Design []DesignRef
	Shell  string
	// RenderScripts are the project's own screenshot or render scripts found in
	// the checkout, as repository-relative paths (D-564).
	RenderScripts []string
}

// Render returns context.md. The reviewer gets the reduced form of
// role_overrides.reviewer: constitution, goal, outcome, boundaries and change, the
// step's acceptance, the diff and the open findings; nothing the coder wrote
// (ACR-15). Boundaries and change are the requirement's, not the coder's, so the
// reviewer sees them (D-111, D-632).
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
	if len(in.Change) > 0 {
		req = append(req, "Change:")
		req = append(req, bullets(in.Change)...)
		if len(in.Others) > 0 && !reviewer {
			req = append(req, "The change list covers the whole requirement; you do only the current step "+in.StepID+" and leave the other steps to their own sessions.")
		}
	}
	req = append(req, bugLines(in.Bug, reviewer)...)
	section("Requirement", req...)
	section("Guarded paths", guardedLines(in, reviewer)...)
	inputSections(section, in, reviewer)
	designSection(section, in, reviewer)

	step := append([]string{"Goal: " + in.StepGoal, "Acceptance:"}, acceptanceLines(in.StepAcceptance, reviewer)...)
	section("Current step "+in.StepID, step...)

	if in.Handoff != nil && !reviewer {
		section("Handoff note", handoffNote(in)...)
	}

	reviewerDecision(section, in, reviewer)

	if in.TestTime != "" {
		section("Test time", in.TestTime)
	}

	if in.Hint != "" {
		section("About the previous attempt", in.Hint+". Commits already on the session branch are kept. Avoid whatever made it hang.")
	}

	if !reviewer {
		var lines []string
		for _, o := range in.Others {
			lines = append(lines, fmt.Sprintf("- %s [%s, %s]: %s", o.ID, o.Type, o.State, o.Goal))
		}
		section("Other steps", lines...)
		section("Discoveries and answered unknowns", bullets(in.Discoveries)...)
		section("Prerequisites", prereqLines(in.Prereqs)...)
		if in.Guidance != "" {
			section("Guidance from the owner or main window (read first; where it disagrees with Previous failure or Previous attempts, follow this)", in.Guidance)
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
		if in.Handoff == nil { // the handoff note carries them
			section("Previous attempts", prev...)
		}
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

// acceptanceLines lists the step's acceptance items. The coder also sees how
// each is verified and, for a command, the tests it selects (D-302).
func acceptanceLines(items []StepAcc, reviewer bool) []string {
	var out []string
	for _, a := range items {
		out = append(out, fmt.Sprintf("- %s: %s", a.ID, a.EARS))
		if reviewer {
			continue
		}
		if a.Verify != "" || a.VerifyDetail != "" {
			out = append(out, fmt.Sprintf("  verify (%s): %s", a.Verify, a.VerifyDetail))
		}
		if names := model.SelectedTests(a.VerifyDetail); a.Verify == string(model.VerifyCommand) && len(names) > 0 {
			out = append(out, "  selects tests: "+strings.Join(names, ", ")+"; name your tests so this command selects them")
		}
	}
	return out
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

// prereqLines tells the coder which prerequisites of the requirement are merged
// (D-512). The squash commit's subject is the requirement title and the id is
// only in its body, so a coder that greps the log for the id finds nothing and
// reports a spec conflict (R-optdesk-293); say where they are instead.
func prereqLines(ps []Prereq) []string {
	if len(ps) == 0 {
		return nil
	}
	out := []string{"These prerequisites of the requirement (`after`) are merged on the default branch and are already in your branch. Their commit subject is the requirement title, not the id, so grepping the log for the id's short form finds nothing. If one still seems missing, do not report spec_conflict for it."}
	for _, p := range ps {
		l := fmt.Sprintf("- %s: merged; its commit message ends with \"Requirement %s\" (`git log --grep='Requirement %s'`)", p.ID, p.ID, p.ID)
		if p.SHA != "" {
			l = fmt.Sprintf("- %s: merged as %s (`git merge-base --is-ancestor %s HEAD`); its commit message ends with \"Requirement %s\"", p.ID, p.SHA, p.SHA, p.ID)
		}
		out = append(out, l)
	}
	return out
}

// reviewerDecision gives the reviewer the guidance of the owner or main window
// as a decision to judge the change against, next to the goal (D-594).
func reviewerDecision(section func(string, ...string), in Input, reviewer bool) {
	if in.Guidance == "" || !reviewer {
		return
	}
	section("Decision recorded when the requirement was taken back",
		"Given by the owner or main window. Judge the change against the goal together with this decision; where it voids or changes part of the goal, follow the decision.", "", in.Guidance)
}
