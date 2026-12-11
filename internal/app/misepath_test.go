package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
)

// test:check-path-carries-mise-dir (D-379): the PATH every check and L0 run gets
// (and so the acceptance program probe, D-309) holds the directory of the mise
// binary found on foremand's own PATH, so `mise exec -- ...` acceptance
// commands resolve in the sandbox; with no mise on foremand's PATH it is the
// plain system PATH.
func TestCheckPathCarriesMiseDir(t *testing.T) {
	home, eff := modelTestEffective(t)
	load := func(t *testing.T) string {
		t.Helper()
		cfg, err := configFromFiles(home, "/srv/home", eff)
		if err != nil {
			t.Fatal(err)
		}
		return cfg.Path
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "mise"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	system := wsgit.SystemPath()

	t.Setenv("PATH", other+":"+bin)
	got := load(t)
	if !strings.Contains(":"+got+":", ":"+bin+":") {
		t.Errorf("Path = %q, want it to carry the mise dir %q", got, bin)
	}
	if strings.Contains(":"+got+":", ":"+other+":") {
		t.Errorf("Path = %q carries a foremand PATH dir that has no mise", got)
	}
	if !strings.HasPrefix(got, system) {
		t.Errorf("Path = %q, the system tools must keep their place first (%q)", got, system)
	}

	t.Setenv("PATH", other)
	if got := load(t); got != system {
		t.Errorf("no mise on PATH: Path = %q, want the system path %q", got, system)
	}
}
