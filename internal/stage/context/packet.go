package context

import (
	"strings"
)

// reviewPacket writes the reviewer's packet (D-155): everything the program
// could read for it, so the reviewer judges instead of exploring. The diff
// section keeps its title: it is the increment since the last review.
func reviewPacket(section func(string, ...string), in Input) {
	if in.Checks != "" {
		section("Checks already done", strings.Split(in.Checks, "\n")...)
	}
	if in.Stat != "" {
		lines := []string{"```", in.Stat, "```"}
		if in.DiffMode != "" {
			lines = append(lines, "The diff below has context: "+in.DiffMode+".")
		}
		section("Changed files", lines...)
	}
	section("Diff since last review", "```diff", strings.TrimRight(in.Diff, "\n"), "```")
	if in.Refs != "" {
		section("Where the changed symbols are used outside the changed files", "```", in.Refs, "```")
	}
}
