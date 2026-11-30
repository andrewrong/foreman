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
