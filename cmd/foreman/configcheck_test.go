package main

import (
	"bytes"
	"strings"
	"testing"
)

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
