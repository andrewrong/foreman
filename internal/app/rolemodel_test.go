package app

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/testkit"
)

const modelTestRuntime = "secrets_dir = \"/srv/s\"\n[parallel]\nworkers = 3\n[sandbox]\nsrt_path = \"/srv/srt\"\nnode_dir = \"/srv/node\"\n" +
	"read_paths = [\"/srv/go\"]\ndeny_roots = [\"/srv/home\"]\n[session_git]\nname = \"fm\"\nemail = \"fm@users.noreply.example\"\n"

func modelTestEffective(t *testing.T) (string, *schema.Effective) {
	t.Helper()
	home := shortHome(t)
	// rolesTOML is a live-like roles.toml: it names no author section and no model.
	testkit.WriteFiles(t, filepath.Join(home, "config"), map[string]string{
		"runtime.toml": modelTestRuntime, "roles.toml": rolesTOML,
		"projects/demo.toml": "repo_path = \"/srv/demo\"\ngithub_repo = \"acme/widgets\"\ndefault_branch = \"main\"\nl0 = [[\"go\", \"test\", \"./...\"]]\n",
	})
	eff, err := schema.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	return home, eff
}

// test:flow-roles-have-models (D-259): every role the blueprint flow dispatches
// with a model resolves to a non-empty model from a roles.toml that does not
// mention it; a missing model failed at dispatch with
// "claude: model required".
func TestFlowRolesHaveModels(t *testing.T) {
	t.Parallel()
	home, eff := modelTestEffective(t)
	cfg, err := configFromFiles(home, "/srv/home", eff)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range blueprint.Stages() {
		if st.Model && cfg.Models[st.Role] == "" {
			t.Errorf("stage %s: role %q resolves to no model", st.Name, st.Role)
		}
	}
}

// test:config-rejects-dispatchable-role-without-model (D-259): a flow role that
// resolves to an empty model refuses the start instead of failing at dispatch.
func TestConfigRejectsDispatchableRoleWithoutModel(t *testing.T) {
	t.Parallel()
	home, eff := modelTestEffective(t)
	delete(eff.Roles, "coder")
	_, err := configFromFiles(home, "/srv/home", eff)
	if err == nil || !strings.Contains(err.Error(), "coder") || !strings.Contains(err.Error(), "model") {
		t.Fatalf("err = %v, want a refusal naming role coder and model", err)
	}
}
