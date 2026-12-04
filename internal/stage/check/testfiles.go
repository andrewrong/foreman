package check

import (
	"path"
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
