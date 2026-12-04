package lint

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const retireDecisions = `decisions:
  - {id: D-001, enforced_by: "test:old-thing；test:kept-thing", status: active}
  - {id: D-002, enforced_by: "test:new-thing", retires_tests: ["test:old-thing"], status: active}
`

// codeRoot builds a repo root holding the given decisions and one Go test file defining the given test functions.
func codeRoot(t *testing.T, decisions string, funcs ...string) (specDir, root string) {
	t.Helper()
	var src strings.Builder
	src.WriteString("package x\n")
	for _, f := range funcs {
		src.WriteString("func " + f + "(t *testing.T) {}\n")
	}
	root = writeSpec(t, map[string]string{
		"spec/decisions.yaml": decisions,
		"pkg/x_test.go":       src.String(),
	})
	return filepath.Join(root, "spec"), root
}

// TestRetiresTestsTargetMustExistEarlier: a retired id must be in an earlier decision's enforced_by.
func TestRetiresTestsTargetMustExistEarlier(t *testing.T) {
	bad := `decisions:
  - {id: D-001, enforced_by: "test:a-b", status: active}
  - {id: D-002, enforced_by: "test:c-d", retires_tests: ["test:nowhere"], status: active}
  - {id: D-003, enforced_by: "test:e-f", status: active}
  - {id: D-004, enforced_by: "test:g-h", retires_tests: ["test:e-f", "test:a-b"], status: active}
  - {id: D-000, enforced_by: "test:i-j", retires_tests: ["test:i-j"], status: active}
`
	fs := Lint(writeSpec(t, map[string]string{"decisions.yaml": bad}))
	if !hasFinding(fs, "F7", "D-002") {
		t.Errorf("unknown retired id not reported: %v", fs)
	}
	if hasFinding(fs, "F7", "D-004") {
		t.Errorf("D-004 retires tests of earlier decisions D-003 and D-001, must be clean: %v", fs)
	}
	if !hasFinding(fs, "F7", "D-000") {
		t.Errorf("a decision cannot retire its own test: %v", fs)
	}
	ok := Lint(writeSpec(t, map[string]string{"decisions.yaml": retireDecisions}))
	if len(ok) != 0 {
		t.Errorf("valid retires_tests flagged: %v", ok)
	}
}

// TestRetiredTestNeedsNoCode: a retired id absent from code is not an error; the same id unretired is.
func TestRetiredTestNeedsNoCode(t *testing.T) {
	spec, root := codeRoot(t, retireDecisions, "TestNewThing", "TestKeptThing")
	if fs := CheckTestsInCode(spec, root); len(fs) != 0 {
		t.Fatalf("retired test reported missing: %v", fs)
	}
	// Only the retiring decision's own status governs: once D-002 is superseded the retirement is void.
	voided := strings.Replace(retireDecisions, `retires_tests: ["test:old-thing"], status: active`, `retires_tests: ["test:old-thing"], status: superseded`, 1)
	spec, root = codeRoot(t, voided, "TestNewThing", "TestKeptThing")
	fs := CheckTestsInCode(spec, root)
	if len(fs) != 1 || fs[0].ID != "D-001" || !strings.Contains(fs[0].Message, "test:old-thing") {
		t.Fatalf("want one finding for test:old-thing on D-001, got %v", fs)
	}
}

// TestMissingTestInActiveDecisionIsError: an enforced_by test absent from code is an F11 error; superseded decisions are exempt.
func TestMissingTestInActiveDecisionIsError(t *testing.T) {
	dec := `decisions:
  - {id: D-001, enforced_by: "test:present-one；test:gone-one", status: active}
  - {id: D-002, enforced_by: "check:gone-two", status: superseded}
  - {id: D-003, enforced_by: "sandbox", status: active}
`
	spec, root := codeRoot(t, dec, "TestPresentOne")
	fs := CheckTestsInCode(spec, root)
	if len(fs) != 1 || fs[0].Rule != "F11" || fs[0].ID != "D-001" || !strings.Contains(fs[0].Message, "test:gone-one") {
		t.Fatalf("want one F11 finding for test:gone-one on D-001, got %v", fs)
	}
}

// TestMissingTestsBaselineAllowsOnlyListed: the frozen baseline silences exactly its ids.
func TestMissingTestsBaselineAllowsOnlyListed(t *testing.T) {
	dec := `decisions:
  - {id: D-001, enforced_by: "test:old-gap；test:new-gap", status: active}
`
	spec, root := codeRoot(t, dec)
	if err := os.WriteFile(filepath.Join(spec, "missing-tests-baseline.yaml"), []byte("ids:\n  - test:old-gap\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fs := CheckTestsInCode(spec, root)
	if len(fs) != 1 || !strings.Contains(fs[0].Message, "test:new-gap") {
		t.Fatalf("want only test:new-gap reported, got %v", fs)
	}
}

// TestSpecTestsInCode is the real-repo check: every enforced test exists, is retired or is baselined.
func TestSpecTestsInCode(t *testing.T) {
	for _, f := range CheckTestsInCode(realSpec, "../../..") {
		t.Errorf("%s", f)
	}
}

// TestTesttraceHonoursRetiresAndBaseline drives tools/testtrace.rb over a fixture repo.
func TestTesttraceHonoursRetiresAndBaseline(t *testing.T) {
	if _, err := exec.LookPath("ruby"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("ruby is required on CI")
		}
		t.Skip("ruby not installed")
	}
	script, _ := filepath.Abs("../../../tools/testtrace.rb")
	run := func(root string) (string, error) {
		cmd := exec.Command("ruby", script, "--write")
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	dec := `decisions:
  - {id: D-001, enforced_by: "test:old-thing；test:old-gap", status: active}
  - {id: D-002, enforced_by: "test:new-thing", retires_tests: ["test:old-thing"], status: active}
`
	_, root := codeRoot(t, dec, "TestNewThing")
	if err := os.WriteFile(filepath.Join(root, "spec", "constitution.yaml"), []byte("articles: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// old-gap is neither retired nor baselined: failure, and old-thing (retired) is not mentioned.
	out, err := run(root)
	if err == nil || !strings.Contains(out, "test:old-gap") || strings.Contains(out, "test:old-thing") {
		t.Fatalf("want failure naming only test:old-gap, got err=%v out=%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(root, "spec", "missing-tests-baseline.yaml"), []byte("ids:\n  - test:old-gap\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := run(root); err != nil {
		t.Fatalf("baselined gap must pass: %v\n%s", err, out)
	}
	b, _ := os.ReadFile(filepath.Join(root, "spec", "tests.yaml"))
	if strings.Contains(string(b), "old-thing") {
		t.Errorf("retired test still listed in tests.yaml:\n%s", b)
	}
}
