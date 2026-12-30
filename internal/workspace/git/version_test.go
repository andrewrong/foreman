package git

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// D-701: --attr-source needs MinVersion; the cases sit around that limit.
func TestVersionAroundTheMinimum(t *testing.T) {
	for out, want := range map[string]struct {
		version string
		ok      bool
	}{
		"git version 1.99.0":                  {"1.99.0", false},
		"git version 2.9.5":                   {"2.9.5", false},
		"git version 2.40.9":                  {"2.40.9", false},
		"git version 2.41":                    {"2.41", true},
		"git version 2.41.0":                  {"2.41.0", true},
		"git version 2.41.0.windows.1":        {"2.41.0.windows.1", true},
		"git version 2.50.1 (Apple Git-155)":  {"2.50.1", true},
		"git version 2.39.5 (Apple Git-154)":  {"2.39.5", false},
		"git version 3.0.0":                   {"3.0.0", true},
		"git version two.41":                  {},
		"git: command line tools are missing": {},
	} {
		bin := filepath.Join(t.TempDir(), "git")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\necho '"+out+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		version, ok, err := Version(context.Background(), bin)
		if version != want.version || ok != want.ok || (err != nil) != (want.version == "") {
			t.Errorf("%q: %q %v %v, want %q %v", out, version, ok, err, want.version, want.ok)
		}
	}
}
