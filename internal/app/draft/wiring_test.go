package draft

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

const wiringProjectTOML = "repo_path = \"/srv/foreman\"\ngithub_repo = \"acme/foreman\"\ndefault_branch = \"dev/v1\"\nl0 = [[\"true\"]]\n\n[draft]\nwiring_modules = [\"cmd/ot\"]\ninput_modules = [\"internal/pages\", \"internal/compute\"]\n"

const plainProjectTOML = "repo_path = \"/srv/foreman\"\ngithub_repo = \"acme/foreman\"\ndefault_branch = \"dev/v1\"\nl0 = [[\"true\"]]\n"

// draftFile is a valid draft file for reqID touching modules, after the given ids.
func draftFile(t *testing.T, reqID string, modules []string, after ...string) string {
	t.Helper()
	m := skillExample(t, "example-draft.json")
	m["req_id"] = reqID
	cur := []any{}
	for _, mod := range modules {
		cur = append(cur, map[string]any{"module": mod})
	}
	m["spec"].(map[string]any)["current"] = cur
	// The wiring rule is under test, not the acceptance programs (D-309): `true`
	// is a shell builtin the program check ignores.
	for _, o := range m["spec"].(map[string]any)["outcome"].([]any) {
		if o := o.(map[string]any); o["verify"] == "command" {
			o["verify_detail"] = "true"
		}
	}
	edges := []any{}
	for _, id := range after {
		edges = append(edges, map[string]any{"req": id})
	}
	m["after"] = edges
	return writeDraft(t, t.TempDir(), "draft.json", m)
}

func wiringHome(t *testing.T, projectTOML string) {
	t.Helper()
	t.Setenv("FOREMAN_HOME", configHome(t, projectTOML))
}

const runtimeTOML = "secrets_dir = \"/srv/s\"\n[parallel]\nworkers = 1\n[sandbox]\nsrt_path = \"/srv/srt\"\nnode_dir = \"/srv/node\"\n" +
	"read_paths = [\"/srv/go\"]\ndeny_roots = [\"/srv/home\"]\n[session_git]\nname = \"fm\"\nemail = \"fm@users.noreply.example\"\n"

const rolesTOML = "[role.intake]\ntimeout = \"20m\"\n[role.planner]\ntimeout = \"20m\"\n[role.coder]\ntimeout = \"20m\"\n" +
	"[role.reviewer]\ntimeout = \"20m\"\n[role.rescuer]\ntimeout = \"20m\"\n[role.diagnoser]\ntimeout = \"20m\"\n[role.improver]\ntimeout = \"20m\"\n"

// configHome is a foreman home whose setup serves one project, foreman.
func configHome(t *testing.T, projectTOML string) string {
	t.Helper()
	home := t.TempDir()
	testkit.WriteFiles(t, filepath.Join(home, "config"), map[string]string{"runtime.toml": runtimeTOML, "roles.toml": rolesTOML, "projects/foreman.toml": projectTOML,
		"sensitive-terms.txt": "# no words\n"})
	return home
}

// D-305: a draft whose current has an input module and no wiring module draws
// a warning with the fix hint; the draft stays valid and the exit code is 0.
func TestDraftCheckWarnsMissingWiringModule(t *testing.T) {
	wiringHome(t, wiringProjectTOML)
	code, out, _ := draftCheck(t, draftFile(t, "R-foreman-1", []string{"internal/pages/summary", "internal/api"}))
	if code != 0 || !strings.Contains(out, ": ok") {
		t.Fatalf("a warning must not block: code %d, stdout %q", code, out)
	}
	for _, want := range []string{"warning:", "internal/pages/summary", "cmd/ot", "outcome item"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q: %q", want, out)
		}
	}
}

func TestDraftCheckWiringModuleInCurrentNoWarning(t *testing.T) {
	wiringHome(t, wiringProjectTOML)
	code, out, _ := draftCheck(t, draftFile(t, "R-foreman-1", []string{"internal/compute", "cmd/ot"}))
	if code != 0 || strings.Contains(out, "warning") {
		t.Fatalf("code %d, stdout %q", code, out)
	}
	// A draft touching no input module is not about wiring either.
	if code, out, _ = draftCheck(t, draftFile(t, "R-foreman-1", []string{"internal/api"})); code != 0 || strings.Contains(out, "warning") {
		t.Fatalf("code %d, stdout %q", code, out)
	}
}

// Without the project's keys the rule is off.
func TestDraftCheckWiringRuleOffWithoutConfig(t *testing.T) {
	wiringHome(t, plainProjectTOML)
	code, out, _ := draftCheck(t, draftFile(t, "R-foreman-1", []string{"internal/pages/summary"}))
	if code != 0 || strings.Contains(out, "warning") {
		t.Fatalf("code %d, stdout %q", code, out)
	}
}
