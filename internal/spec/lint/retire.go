package lint

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// baselineFile is the frozen list of enforced test ids that were already missing from code when F11 was
// introduced (D-303). It only ever shrinks.
const baselineFile = "missing-tests-baseline.yaml"

var (
	decNumRe  = regexp.MustCompile(`^D-(\d+)$`)
	testFunRe = regexp.MustCompile(`(?m)^func (Test[A-Za-z0-9_]*)\(`)
)

func decNum(id string) int {
	m := decNumRe.FindStringSubmatch(id)
	if m == nil {
		return -1
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// retiredSet is the test ids retired by active decisions (D-303 retires_tests).
func retiredSet(decs []map[string]any) map[string]bool {
	out := map[string]bool{}
	for _, d := range decs {
		if isSuperseded(d) {
			continue
		}
		for _, t := range strList(d["retires_tests"]) {
			out[t] = true
		}
	}
	return out
}

// checkRetires implements F7 for retires_tests: every retired id must be named by the enforced_by of a
// decision with a lower number than the retiring one.
func checkRetires(decs []map[string]any) []Finding {
	var out []Finding
	for _, d := range decs {
		id := str(d["id"])
		for _, t := range strList(d["retires_tests"]) {
			found := false
			for _, e := range decs {
				if decNum(str(e["id"])) < decNum(id) && containsName(str(e["enforced_by"]), t) {
					found = true
					break
				}
			}
			if !found {
				out = append(out, Finding{"F7", decisionsFile, id, "retires_tests " + t + " is not in the enforced_by of any earlier decision"})
			}
		}
	}
	return out
}

func containsName(enforced, name string) bool {
	for _, n := range nameRe.FindAllString(enforced, -1) {
		if n == name {
			return true
		}
	}
	return false
}

// CheckTestsInCode implements F11 (D-303): a test:/check: id in the enforced_by of an active decision must
// have a Go test function under repoRoot, unless an active decision retires it or the frozen baseline lists
// it. specDir holds decisions.yaml and the optional baseline file.
func CheckTestsInCode(specDir, repoRoot string) []Finding {
	var doc struct {
		Decisions []map[string]any `yaml:"decisions"`
	}
	names := []string{decisionsFile}
	var shards []string
	for _, dir := range []string{activeDir, archiveDir} {
		g, _ := filepath.Glob(filepath.Join(specDir, dir, "*.yaml"))
		shards = append(shards, g...)
	}
	sort.Strings(shards)
	for _, sh := range shards {
		rel, _ := filepath.Rel(specDir, sh)
		names = append(names, filepath.ToSlash(rel))
	}
	for _, name := range names {
		b, err := os.ReadFile(filepath.Join(specDir, filepath.FromSlash(name)))
		if err != nil {
			return []Finding{{Rule: "F1", File: name, Message: err.Error()}}
		}
		var part struct {
			Decisions []map[string]any `yaml:"decisions"`
		}
		if err := yaml.Unmarshal(b, &part); err != nil {
			return []Finding{{Rule: "F1", File: name, Message: "yaml: " + err.Error()}}
		}
		doc.Decisions = append(doc.Decisions, part.Decisions...)
	}
	retired := retiredSet(doc.Decisions)
	// the older coverage addendum (D-185, D-263): a cumulative retired_tests list on an active decision
	for _, n := range nameRe.FindAllString(coverageMap(doc.Decisions)["retired_tests"], -1) {
		retired[n] = true
	}
	baseline := map[string]bool{}
	if bb, err := os.ReadFile(filepath.Join(specDir, baselineFile)); err == nil {
		var bl struct {
			IDs []string `yaml:"ids"`
		}
		if err := yaml.Unmarshal(bb, &bl); err == nil {
			for _, id := range bl.IDs {
				baseline[id] = true
			}
		}
	}
	have := testFuncs(repoRoot)
	var out []Finding
	for _, d := range doc.Decisions {
		if isSuperseded(d) {
			continue
		}
		seen := map[string]bool{}
		for _, n := range nameRe.FindAllString(str(d["enforced_by"]), -1) {
			if seen[n] || retired[n] || baseline[n] || have[testFuncName(n)] {
				continue
			}
			seen[n] = true
			out = append(out, Finding{"F11", decisionsFile, str(d["id"]), n + " is enforced_by an active decision but has no Go test function " + testFuncName(n) + "; write it, or retire it with retires_tests on a later decision"})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// testFuncName maps test:foo-bar or check:foo-bar to TestFooBar, as tools/testtrace.rb does.
func testFuncName(n string) string {
	_, name, _ := strings.Cut(n, ":")
	var sb strings.Builder
	sb.WriteString("Test")
	for _, p := range strings.Split(name, "-") {
		if p != "" {
			sb.WriteString(strings.ToUpper(p[:1]) + p[1:])
		}
	}
	return sb.String()
}

func testFuncs(root string) map[string]bool {
	have := map[string]bool{}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".claude", ".local", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, "_test.go") {
			return nil
		}
		if src, err := os.ReadFile(p); err == nil {
			for _, m := range testFunRe.FindAllStringSubmatch(string(src), -1) {
				have[m[1]] = true
			}
		}
		return nil
	})
	return have
}
