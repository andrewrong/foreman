package check

import (
	"regexp"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// A `go test -run <pattern>` that matches no test prints "no tests to run" and
// exits 0, so an acceptance item naming a test the coder never wrote passed
// vacuously (D-272). The check stage therefore reads which tests the command
// ran (go test -v prints "=== RUN" for each) and fails the item when a name of
// the -run pattern ran in no package.

var (
	goTestWord = regexp.MustCompile(`\bgo test\b`)
	runLine    = regexp.MustCompile(`(?m)^=== RUN\s+(\S+)`)
	runJSON    = regexp.MustCompile(`"Action":"run"[^\n]*?"Test":"([^"]+)"`)
)

// withVerboseTests makes every `go test` of the command print its test runs.
func withVerboseTests(cmd string) string { return goTestWord.ReplaceAllString(cmd, "go test -v") }

// ranTests are the top-level tests that started in a go test log (-v or -json).
func ranTests(log string) map[string]bool {
	ran := map[string]bool{}
	for _, re := range []*regexp.Regexp{runLine, runJSON} {
		for _, m := range re.FindAllStringSubmatch(log, -1) {
			ran[strings.SplitN(m[1], "/", 2)[0]] = true
		}
	}
	return ran
}

// missingTests are the names of the command's -run patterns that no test in
// the log matched, in the order the command names them.
func missingTests(cmd, log string) []string {
	ran := ranTests(log)
	var miss []string
	for _, p := range model.GoRunPatterns(cmd) {
		re, err := regexp.Compile(p)
		found := false
		for n := range ran {
			if (err == nil && re.MatchString(n)) || (err != nil && strings.Contains(n, p)) {
				found = true
				break
			}
		}
		if !found {
			miss = append(miss, strings.Trim(p, "^$"))
		}
	}
	return miss
}
