package context

import (
	"fmt"
	"strings"
)

// Omitted is a changed file a cut diff leaves out; Added and Deleted are its
// changed lines (-1 for a binary file).
type Omitted struct {
	Path           string
	Added, Deleted int
}

// reviewPacket writes the reviewer's packet (D-155, D-162): the checks the
// program already ran, the changed files and the diff with 3 lines of context.
// When the diff was cut it says so and names every omitted file: the packet is
// then not the whole change and the reviewer reads those files itself. The
// diff section keeps its title: it is the increment since the last review.
func reviewPacket(section func(string, ...string), in Input) {
	if in.Checks != "" {
		section("Checks already done", strings.Split(in.Checks, "\n")...)
	}
	if len(in.RedGreenWarning) > 0 {
		lines := []string{"The check passed, but it could not prove the tests were written red first. This is advisory: it did not block the change, so the call is yours.",
			"Judge whether the tests really pin the acceptance items; if they do not, or the reason below does not hold, request changes.", ""}
		for _, l := range in.RedGreenWarning {
			lines = append(lines, "- "+l)
		}
		section("Red-green not proven", lines...)
	}
	if len(in.Uncovered) > 0 {
		section("Acceptance items without a new test", uncoveredLines(in)...)
	}
	if in.Stat != "" {
		section("Changed files", "```", in.Stat, "```")
	}
	var head []string
	if in.Range != "" {
		head = append(head, "Taken by the program as `git diff "+in.Range+"` (the changes of the right side since it left the left side). Do not work out the base yourself or run this diff again.", "")
	}
	section("Diff since last review", append(head, "```diff", strings.TrimRight(in.Diff, "\n"), "```")...)
	if in.Truncated {
		section("Diff cut: files not shown", omittedLines(in.Omitted)...)
	}
}

// guardedLines tells the reviewer which changed files are guarded paths and the
// coder that guarded paths need no access_request (D-555, D-436): the owner's
// approval is asked by the program at merge (H6), after review, so a missing
// approval is never a finding and never a reason to request access.
func guardedLines(in Input, reviewer bool) []string {
	if !reviewer {
		return []string{"The owner approves changes to guarded paths (for example .github) at merge: the program asks the owner then. Make the change the requirement needs, no wider; do not send an access_request for it."}
	}
	if len(in.Guarded) == 0 {
		return nil
	}
	lines := []string{"These changed files are guarded paths. The program itself asks the owner to approve them at merge (H6), after this review, so approval that is not recorded yet is not a finding, whatever a boundary above says about approval.",
		"Still review their content in full: a change that widens a trigger, adds permissions or secrets access, or edits beyond what the requirement needs stays a finding with its normal severity.", ""}
	for _, f := range in.Guarded {
		lines = append(lines, "- "+f)
	}
	return lines
}

// uncoveredLines lists the acceptance items no test with a covers marker was added
// for, and asks the reviewer to judge each (D-294).
func uncoveredLines(in Input) []string {
	text := map[string]string{}
	for _, a := range in.Outcome {
		text[a.ID] = a.EARS
	}
	lines := []string{"No test added in this change carries a `covers:` marker for these items. For each, judge from the diff and the existing tests:",
		"if it is existing behaviour or hard to state as a test, pass it; if it is really new behaviour with no test, send it back.", ""}
	for _, id := range in.Uncovered {
		lines = append(lines, fmt.Sprintf("- %s: %s", id, text[id]))
	}
	return lines
}

func omittedLines(files []Omitted) []string {
	lines := []string{"The diff above was cut to a size limit and is NOT the whole change. These changed files are not in it;",
		"read them yourself (for example with `git diff` for the file, or open it) before you judge:"}
	for _, f := range files {
		if f.Added < 0 {
			lines = append(lines, fmt.Sprintf("- %s (binary)", f.Path))
			continue
		}
		lines = append(lines, fmt.Sprintf("- %s (+%d -%d)", f.Path, f.Added, f.Deleted))
	}
	return lines
}
