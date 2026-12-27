package model

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// Reading which tests a name selector really ran from the runner's output
// (D-272, D-644). A selector that matches no test exits 0 with go test, vitest
// and jest, so the exit code alone passes a test that was never written.

var (
	runLine = regexp.MustCompile(`(?m)^=== RUN\s+(\S+)`)
	runJSON = regexp.MustCompile(`"Action":"run"[^\n]*?"Test":"([^"]+)"`)

	sgr = regexp.MustCompile("\x1b\\[[0-9;]*m")
	// jsSummary is vitest's "Tests  1 passed | 3 skipped (4)" and jest's
	// "Tests:       1 passed, 2 skipped, 3 total"; the counts are captured.
	jsSummary = regexp.MustCompile(`(?m)^[ \t]*Tests:?[ \t]+(\d+ [^\n]*?)(?:\(\d+\)|\d+ total)[ \t\r]*$`)
)

// Unmatched are the names of cmd's selector that no test in log matched, with
// the flag they were given to. Nothing is reported for output that cannot be
// read. go test must have run with -v, see GoRunPatterns.
func Unmatched(cmd, log string) (flag string, names []string) {
	if miss := missingGoTests(cmd, log); len(miss) > 0 {
		return "-run", miss
	}
	return "-t", NoJSTestRan(cmd, log)
}

// RanGoTests are the top-level tests that started in a go test log (-v or
// -json).
func RanGoTests(log string) map[string]bool {
	ran := map[string]bool{}
	for _, re := range []*regexp.Regexp{runLine, runJSON} {
		for _, m := range re.FindAllStringSubmatch(log, -1) {
			ran[strings.SplitN(m[1], "/", 2)[0]] = true
		}
	}
	return ran
}

// missingGoTests are the names of the command's -run patterns that no test in
// the log matched, in the order the command names them.
func missingGoTests(cmd, log string) []string {
	ran := RanGoTests(log)
	var miss []string
	for _, p := range GoRunPatterns(cmd) {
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

// NoJSTestRan are the vitest or jest name patterns of cmd when log shows that
// no test was executed: every summary counts only skipped and todo tests. A
// command with several runs is reported only when none of them executed one.
func NoJSTestRan(cmd, log string) []string {
	summaries := jsSummary.FindAllStringSubmatch(sgr.ReplaceAllString(log, ""), -1)
	for _, m := range summaries {
		// "expected fail" is a test that ran.
		if strings.Contains(m[1], "passed") || strings.Contains(m[1], "fail") {
			return nil
		}
	}
	if len(summaries) == 0 {
		return nil
	}
	return jsNamePatterns(cmd)
}

// jsNamePatterns are the -t / --testNamePattern values of the vitest and jest
// commands in cmd, run directly or through a launcher.
func jsNamePatterns(cmd string) []string {
	var out []string
	for _, seg := range shellSegments(cmd) {
		toks := shellWords(strings.TrimRight(strings.TrimLeft(seg, " ("), " )")) // a subshell's parentheses
		for len(toks) > 0 && strings.Contains(toks[0], "=") && !strings.HasPrefix(toks[0], "-") {
			toks = toks[1:] // VAR=value prefix
		}
		at := slices.IndexFunc(toks, func(t string) bool {
			name := path.Base(t)
			return name == "vitest" || name == "jest"
		})
		if at < 0 || (at > 0 && !slices.Contains([]string{"npx", "pnpm", "npm", "yarn", "mise"}, toks[0])) {
			continue
		}
		for i := at + 1; i < len(toks); i++ {
			flag, val, joined := strings.Cut(toks[i], "=")
			switch {
			case flag != "-t" && flag != "--testNamePattern":
			case joined:
				out = append(out, val)
			case i+1 < len(toks):
				out = append(out, toks[i+1])
				i++
			}
		}
	}
	return out
}
