package launch

import (
	"os"
	"path/filepath"
	"testing"
)

// The session launcher must not depend on the working directory: keeper
// starts foremand as ./bin/foreman, and the launcher child runs in another
// directory, where that relative path does not exist.
func TestSessionLauncherPathIsAbsolute(t *testing.T) {
	exe, err := SelfExe()
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(exe) {
		t.Fatalf("SelfExe() = %q, want an absolute path", exe)
	}
	t.Chdir(t.TempDir())
	fi, err := os.Stat(exe)
	if err != nil || fi.IsDir() {
		t.Fatalf("SelfExe() = %q is not a file from another directory: %v", exe, err)
	}
}
