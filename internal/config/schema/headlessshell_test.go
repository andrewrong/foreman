package schema

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// test:headless-shell-config (D-524): sandbox.headless_shell loads from
// runtime.toml ("" when unset), and the daemon's start check refuses a path
// that is not an executable file, naming the key.
func TestHeadlessShellConfig(t *testing.T) {
	dir := t.TempDir()
	shell := filepath.Join(dir, "chrome-headless-shell")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e := Defaults()
	if err := applyFile(e, "runtime.toml", []byte("[sandbox]\nheadless_shell = \""+shell+"\"\n")); err != nil {
		t.Fatal(err)
	}
	if got := e.Runtime.Sandbox.HeadlessShell; got != shell || CheckHeadlessShell(got) != nil {
		t.Fatalf("configured shell %q: %v", got, CheckHeadlessShell(got))
	}
	if got := Defaults().Runtime.Sandbox.HeadlessShell; got != "" || CheckHeadlessShell(got) != nil {
		t.Fatalf("unset shell %q must be off", got)
	}
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{filepath.Join(dir, "missing"), plain} {
		if err := CheckHeadlessShell(bad); err == nil || !strings.Contains(err.Error(), "sandbox.headless_shell") {
			t.Errorf("%s: err %v, want a refusal naming sandbox.headless_shell", bad, err)
		}
	}
}
