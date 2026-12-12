package check

import (
	"regexp"
	"strings"
)

var (
	nodeFailHeader = regexp.MustCompile(`^✖ failing tests:\s*$`)
	nodeTestAt     = regexp.MustCompile(`^test at \S+`)
	nodeFailName   = regexp.MustCompile(`^✖ (.+?) \([0-9.]+m?s\)\s*$`)
)

// nodeFailure is one failing test of node:test output (the spec reporter that
// `node --test` and `tsx --test` print): its name and its own output block.
type nodeFailure struct {
	Name  string
	Block string
}

// parseNodeBlocks reads the "failing tests:" summary node:test prints at the
// end of the run: one "test at file:line:col" block per failing test, holding
// the test's name and its error. It returns nil when the log has no summary.
func parseNodeBlocks(out string) []nodeFailure {
	var res []nodeFailure
	in := false
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case nodeFailHeader.MatchString(line):
			in = true
		case !in:
		case nodeTestAt.MatchString(line):
			res = append(res, nodeFailure{})
		case len(res) == 0:
		default:
			cur := &res[len(res)-1]
			if m := nodeFailName.FindStringSubmatch(line); m != nil && cur.Name == "" {
				cur.Name = m[1]
			}
			cur.Block += line + "\n"
		}
	}
	for _, f := range res {
		if f.Name == "" {
			return nil // a block without a name: nothing may be concluded
		}
	}
	return res
}

// ParseNodeFailures returns the names of the failing tests of node:test output,
// or nil when the log has no failing-tests summary.
func ParseNodeFailures(out string) []string {
	var names []string
	for _, f := range parseNodeBlocks(out) {
		names = append(names, f.Name)
	}
	return names
}

// nodeHasRealFailure reports whether the log names its failing node tests and at
// least one of them has no sandbox or network signature in its own block: then
// a sandbox line elsewhere in the log is not what failed the command (D-354).
func nodeHasRealFailure(out string) bool {
	for _, f := range parseNodeBlocks(out) {
		if envTestSignature(f.Block) == "" {
			return true
		}
	}
	return false
}
