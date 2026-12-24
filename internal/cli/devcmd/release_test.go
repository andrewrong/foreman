package devcmd_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

// test:release-assemble-completes-payload (D-525): completes, keeps, or refuses.
func TestReleaseAssembleCompletesPayload(t *testing.T) {
	src, rel := t.TempDir(), t.TempDir()
	testkit.WriteFiles(t, src, map[string]string{"bin/foreman": "built"})
	testkit.WriteFiles(t, rel, map[string]string{"bin/foreman": "installed"})
	assemble := func() (int, string) {
		errb := &bytes.Buffer{}
		return run([]string{"release", "assemble", "--src", src, rel}, errb, errb), errb.String()
	}
	if rc, msg := assemble(); rc != 1 || !strings.Contains(msg, "skills") {
		t.Fatalf("no skills in the checkout: rc %d %q", rc, msg)
	}
	testkit.WriteFiles(t, src, map[string]string{"skills/foreman-submit/SKILL.md": "skill"})
	rc, msg := assemble()
	skill, _ := os.ReadFile(filepath.Join(rel, "skills", "foreman-submit", "SKILL.md"))
	if bin, _ := os.ReadFile(filepath.Join(rel, "bin", "foreman")); rc != 0 || string(skill)+string(bin) != "skillinstalled" {
		t.Fatalf("rc %d %q, skill %q, binary %q", rc, msg, skill, bin)
	}
}
