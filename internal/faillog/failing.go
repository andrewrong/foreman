package faillog

import (
	"regexp"
	"slices"
	"strings"
)

// failingTestRE matches one failing test per line: go test, pytest's summary,
// cargo test, cargo nextest, and the TAP and spec reporters of node:test.
var failingTestRE = regexp.MustCompile(`(?m)^\s*(?:--- FAIL: (\S+)|(?:FAILED|ERROR) (\S+\.py(?:::[^\s\[]+(?:\[.*?\])?)?)|test (\S+) \.\.\. FAILED|FAIL \[[^\]]*\] \S+ (\S+)|not ok \d+ - ([^#\n]+?)[ \t]*$|test at ([^\n]+?):\d+:\d+[ \t]*\r?\n[ \t]*✖ ([^\n]+?)(?: \([\d.]+ms\))?[ \t]*$)`)

// FailingTests lists the failing tests a log names (D-732), without
// duplicates; a node test whose file is known reads "file::name". A build
// failure has none: the log tail carries it. Shared by the check stage (L0
// output), the L1 reader (job logs) and ship (D-737).
func FailingTests(out string) []string {
	seen := map[string]bool{}
	names := []string{}
	for _, m := range failingTestRE.FindAllStringSubmatch(out, -1) {
		parts := slices.DeleteFunc(m[1:], func(s string) bool { return s == "" })
		if name := strings.Join(parts, "::"); !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}
