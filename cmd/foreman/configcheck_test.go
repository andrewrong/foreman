package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// test:config-check-validates-candidates (D-348): `foreman config check
// <file>...` judges the candidate project files as if they sat in projects/
// (replacing a file of the same name, or added) together with the live
// config, exits non-zero with every problem on stderr, and writes nothing
// into FOREMAN_HOME.
func TestConfigCheckValidatesCandidates(t *testing.T) {
	home := keeperHome(t, "")
	t.Setenv("FOREMAN_HOME", home)
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	good := write("pairfob.toml", "repo_path = \"/srv/pairfob\"\ngithub_repo = \"acme/pairfob\"\ndefault_branch = \"main\"\nl0 = [[\"true\"]]\n")
	noL0 := write("other.toml", "repo_path = \"/srv/other\"\ngithub_repo = \"acme/other\"\ndefault_branch = \"main\"\n")
	badKey := write("foreman.toml", "repo_path = \"/srv/foreman\"\ngithub_repo = \"acme/foreman\"\ndefault_branch = \"dev/v1\"\nl0 = [[\"true\"]]\nbogus_key = 1\n")
	dot := write(".hidden.toml", "x = 1\n")
	before := listTree(t, home)

	var out, errb bytes.Buffer
	if code := run([]string{"config", "check", good}, &out, &errb); code != 0 || !strings.Contains(out.String(), "config ok") {
		t.Fatalf("a valid new project: exit %d stdout %q stderr %q", code, out.String(), errb.String())
	}
	out.Reset()
	errb.Reset()
	code := run([]string{"config", "check", good, noL0, badKey, dot}, &out, &errb)
	for _, want := range []string{"projects/other.toml", "l0", "bogus_key", ".hidden.toml"} {
		if code == 0 || !strings.Contains(errb.String(), want) {
			t.Fatalf("exit %d, every problem must be printed, missing %q in %q", code, want, errb.String())
		}
	}
	if strings.Contains(errb.String(), "pairfob.toml") {
		t.Fatalf("the valid candidate was reported: %q", errb.String())
	}
	if code := run([]string{"config", "check", filepath.Join(dir, "missing.toml")}, &out, &errb); code == 0 {
		t.Fatal("an unreadable candidate must fail")
	}
	if after := listTree(t, home); after != before {
		t.Fatalf("config check changed FOREMAN_HOME:\nbefore %s\nafter  %s", before, after)
	}
	out.Reset()
	if code := run([]string{"config", "check"}, &out, &errb); code != 0 {
		t.Fatalf("live config without candidates: exit %d", code)
	}
}

func listTree(t *testing.T, root string) string {
	t.Helper()
	var sb strings.Builder
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		b, _ := os.ReadFile(p)
		fmt.Fprintf(&sb, "%s=%s;", p, b)
		return nil
	})
	return sb.String()
}

// test:config-check-rejects-unknown-section (D-307): `foreman config check`
// loads the live config with this binary's schema: a valid home exits 0, a
// project file with a section this release does not know exits 1 with the
// reason on stderr.
func TestConfigCheckRejectsUnknownSection(t *testing.T) {
	home := keeperHome(t, "")
	t.Setenv("FOREMAN_HOME", home)
	var out, errb bytes.Buffer
	if code := run([]string{"config", "check"}, &out, &errb); code != 0 {
		t.Fatalf("valid config: exit %d: %s", code, errb.String())
	}
	writeConfig(t, home, map[string]string{
		"projects/foreman.toml": "repo_path = \"/srv/foreman\"\ngithub_repo = \"acme/foreman\"\ndefault_branch = \"dev/v1\"\nl0 = [[\"true\"]]\n[future_section]\nkey = 1\n",
	})
	out.Reset()
	errb.Reset()
	if code := run([]string{"config", "check"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "future_section") {
		t.Fatalf("unknown section: exit %d stderr %q", code, errb.String())
	}
	if code := run([]string{"config"}, &out, &errb); code != 2 {
		t.Fatalf("usage: exit %d", code)
	}
}
