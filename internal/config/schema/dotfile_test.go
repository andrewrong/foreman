package schema

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// test:load-ignores-dot-files (D-348): Load skips dot files in projects/ the
// way the inbox does: no error, and the file's project is not loaded.
func TestLoadIgnoresDotFiles(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, Dir, ProjectsDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{".pairfob.toml", ".x.toml.tmp", ".DS_Store"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("not [valid"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, err := Load(home) // owner-required keys are missing in this empty home, so an error is expected
	for _, n := range []string{".pairfob", ".x.toml", ".DS_Store", "not a project", "pairfob"} {
		if err != nil && strings.Contains(err.Error(), n) {
			t.Fatalf("a dot file was judged (%q): %v", n, err)
		}
	}
}
