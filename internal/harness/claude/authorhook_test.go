package claude

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/api"
)

// D-245: an author run gets the same result self-check hook as a coder, with the
// checklist ids it must plan tests for.
func TestAuthorRunHasResultCheckHook(t *testing.T) {
	useFakeClaude(t)
	a, err := New(testLease(t), Config{ReadFile: files(promptFS()), Validator: "/opt/foreman"})
	if err != nil {
		t.Fatal(err)
	}
	spec := coderSpec()
	spec.Role, spec.RunDir, spec.AcceptanceIDs = api.RoleAuthor, "/runs/R-1", []string{"A1"}
	inv, err := a.BuildInvocation(spec)
	if err != nil {
		t.Fatal(err)
	}
	var settings string
	for i, arg := range inv.Argv {
		if arg == "--settings" {
			settings = inv.Argv[i+1]
		}
	}
	if !strings.Contains(settings, "result check --role author --run-id") || !strings.Contains(settings, "--acceptance 'A1'") {
		t.Errorf("settings lack the author result check: %s", settings)
	}
}
