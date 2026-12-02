package lint

import (
	"os"
	"os/exec"
	"testing"
)

// TestTestsYamlFresh: spec/tests.yaml is what tools/testtrace.rb generates from the spec now.
// A merge of two branches that both changed it (union driver, .gitattributes) can leave it
// stale or lost a line; this is where that shows. Fix: ruby tools/testtrace.rb --write.
func TestTestsYamlFresh(t *testing.T) {
	if _, err := exec.LookPath("ruby"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("ruby is required on CI to check spec/tests.yaml")
		}
		t.Skip("ruby not installed")
	}
	cmd := exec.Command("ruby", "tools/testtrace.rb", "--check")
	cmd.Dir = "../../.."
	cmd.Stdin = nil
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
