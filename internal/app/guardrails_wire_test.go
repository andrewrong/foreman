package app

import (
	"slices"
	"testing"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/spec/model"
)

func guardrailIDs(g []model.Guardrail) []string {
	var out []string
	for _, x := range g {
		out = append(out, x.ID)
	}
	return out
}

// test:daemon-loads-guardrails: the daemon's config (what the merge stage of each
// project receives through forProject) carries the embedded spec/guardrails.yaml
// base, foreman-scoped entries only for the project marked foreman_repo, and the
// project's own [guardrails] extra globs (D-063, D-311).
func TestDaemonLoadsGuardrails(t *testing.T) {
	t.Parallel()
	home := shortHome(t)
	const l0 = "l0 = [[\"go\", \"test\", \"./...\"]]\n" // top-level keys come before any table
	writeConfig(t, home, map[string]string{
		"runtime.toml": "secrets_dir = \"/srv/s\"\n[parallel]\nworkers = 3\n[sandbox]\nsrt_path = \"/srv/srt\"\nnode_dir = \"/srv/node\"\n" +
			"read_paths = [\"/srv/go\"]\ndeny_roots = [\"/srv/home\"]\n[session_git]\nname = \"fm\"\nemail = \"fm@users.noreply.example\"\n",
		"roles.toml":             rolesTOML,
		"projects/a-runner.toml": l0 + "repo_path = \"/srv/r\"\ngithub_repo = \"acme/runner\"\ndefault_branch = \"main\"\n[guardrails]\nextra = [\"cmd/**\", \"Dockerfile*\", \"go.mod\"]\n",
		"projects/b-plain.toml":  l0 + "repo_path = \"/srv/p\"\ngithub_repo = \"acme/plain\"\ndefault_branch = \"main\"\n",
		"projects/c-self.toml":   l0 + "repo_path = \"/srv/f\"\ngithub_repo = \"acme/foreman\"\ndefault_branch = \"main\"\n[guardrails]\nforeman_repo = true\n",
	})
	eff, err := schema.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := configFromFiles(home, "/srv/home", eff)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]model.Guardrail{}
	for _, pc := range cfg.projectConfigs() {
		got[pc.Name] = cfg.forProject(pc).Guardrails
	}
	runner, plain, self := got["a-runner"], got["b-plain"], got["c-self"]
	if h := model.Hits(runner, []string{"spec/constitution.yaml", "cmd/x/main.go", "Dockerfile.dev", "go.mod"}); len(h) != 4 {
		t.Errorf("runner hits = %v, want base + 3 extras", h)
	}
	if h := model.Hits(plain, []string{"cmd/x/main.go", "go.mod"}); len(h) != 0 {
		t.Errorf("project without extras hit %v: another project's extras leaked", h)
	}
	if !slices.Contains(guardrailIDs(plain), "G-01") || slices.Contains(guardrailIDs(plain), "G-06") {
		t.Errorf("plain project list = %v, want base without foreman-scoped", guardrailIDs(plain))
	}
	if h := model.Hits(self, []string{"internal/pipeline/state/x.go"}); len(h) != 1 {
		t.Errorf("foreman_repo project lacks the foreman-scoped entries: %v", guardrailIDs(self))
	}
}
