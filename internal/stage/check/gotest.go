package check

import (
	"regexp"
	"sort"
	"strings"
)

// PkgFailure is the failing top-level tests of one package, as `go test`
// printed them.
type PkgFailure struct {
	Pkg   string
	Tests []string // sorted, no duplicates
}

var (
	goFailTest = regexp.MustCompile(`^--- FAIL: ([^\s/]+)`)
	goFailPkg  = regexp.MustCompile(`^FAIL\t(\S+)(?:\t|\s+\[)`)
)

// ParseGoFailures reads the plain output of `go test` and returns, per
// package, the top-level tests that failed. It returns nil unless every
// failing package is explained by at least one named test and every named
// test belongs to a package line: a build failure, a timeout or a panic leaves
// a package without tests, and then nothing may be concluded from the names.
func ParseGoFailures(out string) []PkgFailure {
	var pending []string
	var res []PkgFailure
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if m := goFailTest.FindStringSubmatch(line); m != nil {
			if !seen[m[1]] {
				seen[m[1]] = true
				pending = append(pending, m[1])
			}
			continue
		}
		if m := goFailPkg.FindStringSubmatch(line); m != nil {
			if len(pending) == 0 {
				return nil
			}
			sort.Strings(pending)
			res = append(res, PkgFailure{Pkg: m[1], Tests: pending})
			pending, seen = nil, map[string]bool{}
		}
	}
	if len(pending) > 0 {
		return nil
	}
	return res
}

// RunPattern is the -run regexp that selects exactly the given tests.
func RunPattern(tests []string) string {
	q := make([]string, len(tests))
	for i, t := range tests {
		q[i] = regexp.QuoteMeta(t)
	}
	return "^(" + strings.Join(q, "|") + ")$"
}

// failureNames flattens failures to the names handed to the scheduler as
// FailingTests: bare test names for one package, pkg.Test for several.
func failureNames(fs []PkgFailure) []string {
	names := []string{}
	for _, f := range fs {
		for _, t := range f.Tests {
			if len(fs) > 1 {
				t = f.Pkg + "." + t
			}
			names = append(names, t)
		}
	}
	return names
}
