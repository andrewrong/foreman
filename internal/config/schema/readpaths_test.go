package schema

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readRel(t *testing.T, home, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, Dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Since D-085 the toolchain comes from mise, so sandbox.read_paths = [] is a
// valid value; leaving the key out is still an error, and the other owner
// lists stay non-empty.
func TestConfigReadPathsMayBeEmpty(t *testing.T) {
	home := t.TempDir()
	writeOwner(t, home, nil)
	rt := readRel(t, home, RuntimeFile)

	write(t, home, RuntimeFile, strings.Replace(rt, `read_paths = ["/srv/example/go"]`, "read_paths = []", 1))
	e, err := Load(home)
	if err != nil {
		t.Fatalf("empty read_paths refused: %v", err)
	}
	if len(e.Runtime.Sandbox.ReadPaths) != 0 {
		t.Errorf("ReadPaths = %v", e.Runtime.Sandbox.ReadPaths)
	}

	write(t, home, RuntimeFile, strings.Replace(rt, `read_paths = ["/srv/example/go"]`+"\n", "", 1))
	if _, err := Load(home); err == nil || !strings.Contains(err.Error(), "sandbox.read_paths") {
		t.Errorf("absent read_paths: err = %v, want it to name sandbox.read_paths", err)
	}

	write(t, home, RuntimeFile, strings.Replace(rt, `deny_roots = ["/srv/example/ownerhome"]`, "deny_roots = []", 1))
	if _, err := Load(home); err == nil || !strings.Contains(err.Error(), "sandbox.deny_roots") {
		t.Errorf("empty deny_roots: err = %v, want it to name sandbox.deny_roots", err)
	}
}
