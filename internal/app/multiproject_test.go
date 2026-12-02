package app

import (
	"reflect"
	"testing"

	"github.com/andrewrong/foreman/internal/config/schema"
)

// D-100: the daemon serves every file of config/projects/, each with its own
// remote, l0, l0_full_on and l0_budget.timeout (D-195); the first by name is Config's own project.
func TestConfigFromFilesServesEveryProject(t *testing.T) {
	t.Parallel()
	home := shortHome(t)
	writeConfig(t, home, map[string]string{
		"runtime.toml": "secrets_dir = \"/srv/s\"\n[parallel]\nworkers = 3\n[sandbox]\nsrt_path = \"/srv/srt\"\nnode_dir = \"/srv/node\"\n" +
			"read_paths = [\"/srv/go\"]\ndeny_roots = [\"/srv/home\"]\n[session_git]\nname = \"fm\"\nemail = \"fm@users.noreply.example\"\n",
		"roles.toml":            rolesTOML,
		"projects/sandbox.toml": "repo_path = \"/srv/sandbox\"\ngithub_repo = \"acme/sandbox\"\ndefault_branch = \"main\"\nl0 = [[\"go\", \"test\", \"./...\"]]\n",
		"projects/big.toml": "repo_path = \"/srv/big\"\ngithub_repo = \"acme/big\"\ndefault_branch = \"main\"\n" +
			"l0 = [[\"go\", \"test\", \"{affected_go_packages}\"]]\nl0_full_on = [\"go.mod\", \"contracts/**\"]\n[l0_budget]\ntimeout = \"10m\"\n[pr]\nbody_append = \"Contracts: unchanged\"\nbody_must_match = [\"^Contracts: \"]\n",
	})
	eff, err := schema.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := configFromFiles(home, "/srv/home", eff)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.ProjectNames(); !reflect.DeepEqual(got, []string{"big", "sandbox"}) {
		t.Fatalf("projects %q, want big then sandbox", got)
	}
	big, sandbox := cfg.projectConfigs()[0], cfg.projectConfigs()[1]
	if big.Remote != "https://github.com/acme/big.git" || sandbox.Remote != "https://github.com/acme/sandbox.git" ||
		!reflect.DeepEqual(big.L0FullOn, []string{"go.mod", "contracts/**"}) || !reflect.DeepEqual(big.PRBodyMustMatch, []string{"^Contracts: "}) ||
		!reflect.DeepEqual(sandbox.L0, [][]string{{"go", "test", "./..."}}) || len(sandbox.L0FullOn) != 0 || big.PRBodyAppend != "Contracts: unchanged" || cfg.forProject(big).L0Timeout.Minutes() != 10 || cfg.forProject(sandbox).L0Timeout.Seconds() != 120 || sandbox.PRBodyAppend != "" {
		t.Errorf("per-project values mixed up: %+v / %+v", big, sandbox)
	}
	// Each project's sandbox policy denies the other's mirror and integration directory.
	pc := cfg.forProject(sandbox)
	in := sessionPolicy(pc, home+"/projects/sandbox/integrate", home+"/projects/sandbox/repo.git", "main")
	want := map[string]bool{home + "/projects/big/repo.git": false, home + "/projects/big/integrate": false}
	for _, d := range in.DenyWrite {
		if _, ok := want[d]; ok {
			want[d] = true
		}
	}
	for d, seen := range want {
		if !seen {
			t.Errorf("deny-write lacks %s: %v", d, in.DenyWrite)
		}
	}
}

// D-103: access.local_bind turns on loopback binding in the sandbox of that
// project's sessions and L0 only; another project keeps the default (off).
func TestLocalBindPerProject(t *testing.T) {
	t.Parallel()
	home := shortHome(t)
	writeConfig(t, home, map[string]string{
		"runtime.toml": "secrets_dir = \"/srv/s\"\n[parallel]\nworkers = 3\n[sandbox]\nsrt_path = \"/srv/srt\"\nnode_dir = \"/srv/node\"\n" +
			"read_paths = [\"/srv/go\"]\ndeny_roots = [\"/srv/home\"]\n[session_git]\nname = \"fm\"\nemail = \"fm@users.noreply.example\"\n",
		"roles.toml":            rolesTOML,
		"projects/sandbox.toml": "repo_path = \"/srv/sandbox\"\ngithub_repo = \"acme/sandbox\"\ndefault_branch = \"main\"\nl0 = [[\"go\", \"test\", \"./...\"]]\n",
		"projects/big.toml": "repo_path = \"/srv/big\"\ngithub_repo = \"acme/big\"\ndefault_branch = \"main\"\nl0 = [[\"go\", \"test\", \"./...\"]]\n" +
			"[access]\nlocal_bind = true\n",
	})
	eff, err := schema.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := configFromFiles(home, "/srv/home", eff)
	if err != nil {
		t.Fatal(err)
	}
	for _, pc := range cfg.projectConfigs() {
		in := sessionPolicy(cfg.forProject(pc), home+"/projects/"+pc.Name+"/integrate", home+"/projects/"+pc.Name+"/repo.git", "main")
		if want := pc.Name == "big"; in.LocalBind != want {
			t.Errorf("project %s: sandbox LocalBind %v, want %v", pc.Name, in.LocalBind, want)
		}
	}
}
