package context

import (
	"fmt"
	"strings"
)

// reviewPacket writes the reviewer's packet (D-155): everything the program
// could read for it, so the reviewer judges instead of exploring.
func reviewPacket(section func(string, ...string), in Input) {
	if in.Checks != "" {
		section("Checks already done", strings.Split(in.Checks, "\n")...)
	}
	if in.Stat != "" {
		section("Changed files", "```", in.Stat, "```")
	}
	title := "Diff to review (since the last review when there was one)"
	if in.DiffMode != "" {
		title += fmt.Sprintf("; context: %s", in.DiffMode)
	}
	section(title, "```diff", strings.TrimRight(in.Diff, "\n"), "```")
	if in.Refs != "" {
		section("Where the changed symbols are used outside the changed files", "```", in.Refs, "```")
	}
}
