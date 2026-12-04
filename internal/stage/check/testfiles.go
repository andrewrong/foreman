package check

import (
	"path"
	"regexp"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// redForRightReason: a named failing test, or the compiler's words for code
// that does not exist yet.
func redForRightReason(ev model.Event) bool {
	if len(ev.FailingTests) > 0 {
		return true
	}
	for _, m := range []string{"undefined:", "has no field or method"} {
		if strings.Contains(ev.LogTail, m) {
			return true
		}
	}
	return pytestRed(ev.LogTail)
}

var missingPkgLine = regexp.MustCompile(`(?m)^(\S+): no non-test Go files in |package (\S+) is not in std|no required module provides package ([^\s;:]+)`)

// missingProdCode says whether a build failure only means "the code under test
// does not exist yet": every missing package the log names is the directory of
// one of the added test files (a test written before its new package). Other
// build errors, or a missing package of somewhere else, are not red.
func missingProdCode(out string, testFiles []string) bool {
	ms := missingPkgLine.FindAllStringSubmatch(out, -1)
	for _, m := range ms {
		pkg := m[1] + m[2] + m[3]
		ok := false
		for _, f := range testFiles {
			if d := strings.Trim(path.Dir(f), "."); d != "" && (pkg == d || strings.HasSuffix(pkg, "/"+d)) {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	return len(ms) > 0
}

// IsTestFile says whether a repository path is a test file by the common
// conventions of the languages foreman manages: the name or the directory.
func IsTestFile(p string) bool {
	dir, name := path.Split(p)
	for _, d := range strings.Split(strings.Trim(dir, "/"), "/") {
		switch d {
		case "test", "tests", "__tests__", "testdata":
			return true
		}
	}
	stem := strings.TrimSuffix(name, path.Ext(name))
	return strings.HasPrefix(name, "test_") || strings.HasSuffix(stem, "_test") || strings.HasSuffix(stem, "_spec") ||
		strings.HasSuffix(stem, ".test") || strings.HasSuffix(stem, ".spec")
}
