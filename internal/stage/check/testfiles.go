package check

import (
	"path"
	"strings"
)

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
