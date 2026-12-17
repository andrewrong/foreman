package schema

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// D-499: tmp_root is unset by default (the system temp dirs, as before), read
// from runtime.toml, and must be an absolute path short enough for the
// per-Run short TMPDIR (D-102).
// test:tmp-root-config
func TestTmpRootConfig(t *testing.T) {
	home := t.TempDir()
	writeOwner(t, home, nil)
	e, err := Load(home)
	if err != nil || e.Runtime.TmpRoot != "" {
		t.Fatalf("default: %q, %v; want unset", e.Runtime.TmpRoot, err)
	}
	p := filepath.Join(home, Dir, RuntimeFile)
	orig, _ := os.ReadFile(p)
	write := func(line string) {
		t.Helper()
		if err := os.WriteFile(p, append([]byte(line+"\n"), orig...), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`tmp_root = "/ram"`)
	e, err = Load(home)
	if err != nil || e.Runtime.TmpRoot != "/ram" {
		t.Fatalf("from the file: %q, %v", e.Runtime.TmpRoot, err)
	}
	for _, bad := range []string{`tmp_root = "ram"`, `tmp_root = "/a-ram-disk-with-a-long-name"`} {
		write(bad)
		if _, err := Load(home); err == nil || !strings.Contains(err.Error(), "tmp_root") {
			t.Errorf("%s: %v, want a tmp_root error", bad, err)
		}
	}
}
