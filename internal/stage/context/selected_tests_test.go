package context

import (
	"strings"
	"testing"
)

// test:coder-context-lists-acceptance-test-names (D-302): under each
// verify=command item the coder's context.md names the tests the command
// selects and tells the coder to name its tests so the command runs them. A
// command whose selector cannot be read shows only the raw command; the
// reviewer's context has no such line.
func TestCoderContextListsAcceptanceTestNames(t *testing.T) {
	in := sample()
	in.Role = "coder"
	in.StepAcceptance = []StepAcc{
		{ID: "A1", EARS: "e1", Verify: "command", VerifyDetail: "go test ./pkg/... -run 'TestSum|TestPhantom'"},
		{ID: "A2", EARS: "e2", Verify: "command", VerifyDetail: "pytest tests -k test_total"},
		{ID: "A3", EARS: "e3", Verify: "command", VerifyDetail: "npm test"},
	}
	out := Render(in)
	for _, want := range []string{
		"  verify (command): go test ./pkg/... -run 'TestSum|TestPhantom'\n  selects tests: TestSum, TestPhantom; name your tests so this command selects them",
		"  selects tests: test_total; name your tests so this command selects them",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("coder context lacks %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "selects tests:"); n != 2 {
		t.Errorf("%d selects-tests lines, want 2 (npm test has no readable selector):\n%s", n, out)
	}
	in.Role = "reviewer"
	if out := Render(in); strings.Contains(out, "selects tests:") {
		t.Errorf("reviewer context carries the test-name line:\n%s", out)
	}
}
