package repocheck

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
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

// TestWebModuleIsV1: D-491 moves the read-only web dashboard into v1, so the
// web module is not phase v2 and internal/web is not merely planned.
func TestWebModuleIsV1(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(modulesPath)))
	if err != nil {
		t.Fatal(err)
	}
	var line string
	for _, l := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "- { module: web,") {
			line = l
		}
	}
	if line == "" {
		t.Fatal("modules.yaml has no web module")
	}
	if strings.Contains(line, "phase:") {
		t.Errorf("web module still carries a phase marker: %s", line)
	}
	mods, err := loadModules(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range mods.Planned {
		if p.Package == "internal/web" {
			t.Errorf("internal/web is still listed as planned")
		}
	}
	if _, err := os.Stat(filepath.Join(root, "internal", "web", "web.go")); err != nil {
		t.Errorf("internal/web has no code: %v", err)
	}
}
