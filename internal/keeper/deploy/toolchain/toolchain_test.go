package toolchain

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// test:keeper-toolchain-env (D-417): the inherited toolchain variables
// never reach a build; Go is told not to fetch or switch toolchains.
func TestKeeperToolchainEnv(t *testing.T) {
	t.Parallel()
	in := []string{"HOME=/h", "GOROOT=/x", "GOBIN=/b", "GOTOOLCHAIN=go1.99", "MISE_DATA_DIR=/m", "__MISE_DIFF=zz", "GOPATH=/p", "PATH=/usr/bin"}
	got := Env(in)
	want := []string{"HOME=/h", "GOPATH=/p", "PATH=/usr/bin", "GOTOOLCHAIN=local"}
	if !slices.Equal(got, want) {
		t.Fatalf("Env = %v, want %v", got, want)
	}
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// test:keeper-toolchain-preflight (D-417): mise.toml must exist; its go
// must not be older than go.mod's go; a differing toolchain line only warns.
func TestKeeperToolchainPreflight(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, mise, gomod string
		err, warn         string // substrings
	}{
		{"no mise.toml", "", "", "mise.toml", ""},
		{"no go.mod", "[tools]\ngo = \"1.26.10\"\n", "", "", ""},
		{"no go in mise", "[tools]\nbun = \"1.4.2\"\n", "module m\ngo 1.27.1\n", "", ""},
		{"too old", "[tools]\ngo = \"1.26.10\"\n", "module m\ngo 1.27.1\n", "go 1.26.10", ""},
		{"prefix covers", "[tools]\ngo = \"1.27\"\n", "module m\ngo 1.27.1\n", "", ""},
		{"prefix too old", "[tools]\ngo = \"1.26\"\n", "module m\ngo 1.27.1\n", "go 1.26", ""},
		{"table form", "[tools]\ngo = { version = \"1.26.10\" }\n", "module m\ngo 1.27.1\n", "go 1.26.10", ""},
		{"latest", "[tools]\ngo = \"latest\"\n", "module m\ngo 1.27.1\n", "", ""},
		{"same toolchain", "[tools]\ngo = \"1.26.12\"\n", "module m\ngo 1.25.0\ntoolchain go1.26.12\n", "", ""},
		{"toolchain differs", "[tools]\ngo = \"1.26.10\"\n", "module m\ngo 1.25.0\ntoolchain go1.26.12\n", "", "toolchain go1.26.12"},
	} {
		dir := t.TempDir()
		if c.mise != "" {
			write(t, dir, "mise.toml", c.mise)
		}
		if c.gomod != "" {
			write(t, dir, "go.mod", c.gomod)
		}
		warn, err := Preflight(dir)
		if (err == nil) != (c.err == "") || (err != nil && !strings.Contains(err.Error(), c.err)) {
			t.Fatalf("%s: err = %v, want %q", c.name, err, c.err)
		}
		if err != nil && c.err != "mise.toml" && !strings.Contains(err.Error(), "go.mod") {
			t.Fatalf("%s: the refusal does not name go.mod: %v", c.name, err)
		}
		if (warn == "") != (c.warn == "") || !strings.Contains(warn, c.warn) {
			t.Fatalf("%s: warning = %q, want %q", c.name, warn, c.warn)
		}
	}
}
