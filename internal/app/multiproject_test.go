package app

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// D-100: the daemon serves every file of config/projects/, each with its own
// remote, l0, l0_full_on and l0_budget.timeout (D-195); the first by name is Config's own project.
func TestConfigFromFilesServesEveryProject(t *testing.T) {
	t.Parallel()
	home, cfg, err := projectsConfig(t, "", map[string]string{"sandbox": "",
		"big": "l0 = [[\"go\", \"test\", \"{affected_go_packages}\"]]\nl0_full_on = [\"go.mod\", \"contracts/**\"]\n[l0_budget]\ntimeout = \"10m\"\n[pr]\nbody_append = \"Contracts: unchanged\"\nbody_must_match = [\"^Contracts: \"]\n"})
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
	home, cfg, err := projectsConfig(t, "", map[string]string{"sandbox": "", "big": "[access]\nlocal_bind = true\n"})
	if err != nil {
		t.Fatal(err)
	}
	for name, in := range projectPolicies(home, cfg) {
		if want := name == "big"; in.LocalBind != want {
			t.Errorf("project %s: sandbox LocalBind %v, want %v", name, in.LocalBind, want)
		}
	}
}

// projectsConfig writes a config/projects/<name>.toml per entry (value appended
// to a minimal project; sandboxExtra joins [sandbox]) and loads the Config.
func projectsConfig(t *testing.T, sandboxExtra string, projects map[string]string, seed ...string) (string, Config, error) {
	t.Helper()
	home := shortHome(t)
	files := map[string]string{"roles.toml": rolesTOML, "runtime.toml": strings.Replace(modelTestRuntime, "[sandbox]\n", "[sandbox]\n"+sandboxExtra, 1)}
	for n, extra := range projects {
		l0 := "l0 = [[\"go\", \"test\", \"./...\"]]\n" // top-level keys come before any table
		if strings.Contains(extra, "l0 = ") {
			l0 = ""
		}
		files["projects/"+n+".toml"] = "repo_path = \"/srv/" + n + "\"\ngithub_repo = \"acme/" + n + "\"\ndefault_branch = \"main\"\n" + l0 + extra
	}
	for _, rel := range seed { // further config files, one word each
		files[rel] = "axolotl\n"
	}
	testkit.WriteFiles(t, filepath.Join(home, "config"), files)
	eff, err := schema.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := configFromFiles(home, "/srv/home", eff)
	return home, cfg, err
}

// projectPolicies is each project's sandbox policy inputs, as the daemon
// builds them for sessions, L0 and the onboarding trial.
func projectPolicies(home string, cfg Config) map[string]policy.Inputs {
	out := map[string]policy.Inputs{}
	for _, pc := range cfg.projectConfigs() {
		out[pc.Name] = sessionPolicy(cfg.forProject(pc), home+"/projects/"+pc.Name+"/integrate", home+"/projects/"+pc.Name+"/repo.git", "main")
	}
	return out
}

// D-365: access.r1_declared reaches the sandbox network allowlist of that
// project's sessions, L0 and onboarding trial; without it only the R0 hosts.
func TestR1DeclaredHostsReachSandbox(t *testing.T) {
	t.Parallel()
	home, cfg, err := projectsConfig(t, "deny_loopback_ports = [19003]\n", map[string]string{"plain": "", "ts": "[access]\nr1_declared = [\"github.com\", \"releases.example.test\"]\n"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cfg.LoopbackAddrs, "127.0.0.1:27741") || !slices.Contains(cfg.LoopbackAddrs, "127.0.0.1:19003") { // D-650, D-652
		t.Errorf("foreman web or a configured port is not among the live addresses: %v", cfg.LoopbackAddrs)
	}
	ins := projectPolicies(home, cfg) // policy.New turns ExtraHosts into allowedDomains (TestPolicyLocalBindAndDeterminism)
	if got := ins["ts"].ExtraHosts; !slices.Equal(got, []string{"github.com", "releases.example.test"}) {
		t.Errorf("project with r1_declared: ExtraHosts %v", got)
	}
	if got := ins["plain"].ExtraHosts; len(got) != 0 || !slices.Equal(ins["plain"].Families, policy.AllFamilies()) {
		t.Errorf("project without r1_declared: ExtraHosts %v, families %v; want only the R0 package hosts", got, ins["plain"].Families)
	}
}

// D-692: require_terms of a project file reaches that project's gate.
func TestRequireTermsReachesProjectGate(t *testing.T) {
	t.Parallel()
	_, cfg, err := projectsConfig(t, "", map[string]string{"a": "require_terms = true\n", "b": "require_terms = true\n", "c": ""}, "projects/a.terms.txt") // b has no list: it still loads
	if err != nil {
		t.Fatal(err)
	}
	for _, pc := range cfg.projectConfigs() {
		pc.SecretScanWaive = pc.Name // D-704
		if got, want := (&App{}).gateProof(cfg.forProject(pc)), pc.Name != "c"; got.RequireTerms != want || got.LeaksWaived != pc.Name {
			t.Errorf("project %s: gate %+v, want require_terms %v", pc.Name, got, want)
		}
	}
}
