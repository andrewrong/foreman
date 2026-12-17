package repocheck

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestWebNoGithubImport: the web process has no GitHub access (D-490, MD-1).
// The whole transitive dependency closure of internal/web must contain
// neither the forge and harness packages nor a GitHub client library.
func TestWebNoGithubImport(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	cmd := exec.Command("go", "list", "-deps", "./internal/web")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOPROXY=off")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -deps: %v: %s", err, stderr.String())
	}
	deps := strings.Fields(string(out))
	if len(deps) == 0 {
		t.Fatal("go list -deps returned nothing")
	}
	banned := []string{"/internal/forge", "/internal/harness", "github.com/google/go-github", "githubv4", "/internal/secrets"}
	for _, d := range deps {
		for _, b := range banned {
			if strings.Contains(d, b) {
				t.Errorf("internal/web depends on %s (matches %q): the web process must not reach GitHub or the model (D-490)", d, b)
			}
		}
	}
}
