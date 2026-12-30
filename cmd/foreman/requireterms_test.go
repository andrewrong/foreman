package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

// TestConfigCheckRequiredTermsList: a project that declares its word list
// (require_terms) makes `foreman config check` exit 3 and name it while the
// list is missing, misnamed or has no word; the config itself still loads, and
// without the declaration nothing changes (D-692).
func TestConfigCheckRequiredTermsList(t *testing.T) {
	home := keeperHome(t, "")
	t.Setenv("FOREMAN_HOME", home)
	project := "repo_path = \"/srv/foreman\"\ngithub_repo = \"acme/foreman\"\ndefault_branch = \"dev/v1\"\nl0 = [[\"true\"]]\n"
	check := func() (int, string) {
		var out, errb bytes.Buffer
		code := run([]string{"config", "check"}, &out, &errb)
		return code, errb.String()
	}
	writeConfig(t, home, map[string]string{"projects/foreman.toml": project})
	if code, errs := check(); code != 0 {
		t.Fatalf("no declaration: exit %d: %s", code, errs)
	}
	writeConfig(t, home, map[string]string{"projects/foreman.toml": project + "require_terms = true\n"})
	refused := func(state string) {
		t.Helper()
		code, errs := check()
		if code != 3 || !strings.Contains(errs, "项目 foreman") || !strings.Contains(errs, "require_terms") || !strings.Contains(errs, "projects/foreman.terms.txt") {
			t.Errorf("%s: exit %d: %q", state, code, errs)
		}
	}
	refused("missing")
	testkit.WriteFile(t, filepath.Join(home, "config", "projects", "forman.terms.txt"), "axolotl\n")
	refused("misnamed")
	list := filepath.Join(home, "config", "projects", "foreman.terms.txt")
	testkit.WriteFile(t, list, "# comment\n\n")
	refused("empty")
	testkit.WriteFile(t, list, "axolotl\n")
	if code, errs := check(); code != 0 {
		t.Errorf("filled list: exit %d: %s", code, errs)
	}
}
