package check

import (
	"path"
	"regexp"
	"strings"
)

// testDecl is one test function of a test file and the acceptance items its
// "covers: A<n>" markers name (D-282).
type testDecl struct {
	Name   string
	Covers []string
}

var (
	goTestDecl = regexp.MustCompile(`^func (Test\w+)\(`)
	pyTestDecl = regexp.MustCompile(`^\s*(?:async\s+)?def (test_\w+)\(`)
	jsTestDecl = regexp.MustCompile(`^\s*(?:it|test)\(\s*['"` + "`" + `]([^'"` + "`" + `]+)['"` + "`" + `]`)
	rsTestDecl = regexp.MustCompile(`^\s*(?:pub\s+)?(?:async\s+)?fn (\w+)\(`)
	coversMark = regexp.MustCompile(`covers:\s*(A\d+(?:\s*,\s*A\d+)*)`)
	itemID     = regexp.MustCompile(`A\d+`)
)

// declOf names the test a source line declares, per the file's language.
func declOf(ext, line string, rustTest *bool) string {
	switch ext {
	case ".go":
		if m := goTestDecl.FindStringSubmatch(line); m != nil {
			return m[1]
		}
	case ".py":
		if m := pyTestDecl.FindStringSubmatch(line); m != nil {
			return m[1]
		}
	case ".js", ".ts", ".jsx", ".tsx", ".mjs":
		if m := jsTestDecl.FindStringSubmatch(line); m != nil {
			return m[1]
		}
	case ".rs":
		if strings.Contains(line, "#[test]") || strings.Contains(line, "#[tokio::test]") {
			*rustTest = true
			return ""
		}
		if m := rsTestDecl.FindStringSubmatch(line); m != nil && *rustTest {
			*rustTest = false
			return m[1]
		}
	}
	return ""
}

func isComment(line string) bool {
	t := strings.TrimSpace(line)
	return t == "" || strings.HasPrefix(t, "//") || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "/*") || strings.HasPrefix(t, "*")
}

// scanTests lists the tests a file declares. A covers marker belongs to the test
// whose comment block it ends (the next code line declares a test), else to the
// test it sits in.
func scanTests(file, src string) []testDecl {
	ext := path.Ext(file)
	lines := strings.Split(src, "\n")
	var tests []testDecl
	rustTest := false
	declAt := make([]string, len(lines))
	for i, l := range lines {
		declAt[i] = declOf(ext, l, &rustTest)
	}
	idx := map[string]int{}
	cur := -1
	add := func(name string) int {
		if i, ok := idx[name]; ok {
			return i
		}
		idx[name] = len(tests)
		tests = append(tests, testDecl{Name: name})
		return len(tests) - 1
	}
	for i, l := range lines {
		if declAt[i] != "" {
			cur = add(declAt[i])
		}
		m := coversMark.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		target := cur
		for j := i + 1; j < len(lines); j++ { // a marker above a declaration is that test's
			if isComment(lines[j]) || strings.HasPrefix(strings.TrimSpace(lines[j]), "#[") {
				continue
			}
			if declAt[j] != "" {
				target = add(declAt[j])
			}
			break
		}
		if target >= 0 {
			tests[target].Covers = append(tests[target].Covers, itemID.FindAllString(m[1], -1)...)
		}
	}
	return tests
}
