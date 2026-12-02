package schema

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, home, rel, content string) {
	t.Helper()
	p := filepath.Join(home, Dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// rolesText renders a roles.toml that sets the owner-required timeout of every
// role, plus extra lines per role.
func rolesText(extra map[string]string) string {
	var b strings.Builder
	for _, n := range RoleNames() {
		b.WriteString("[role." + n + "]\ntimeout = \"30m\"\n" + extra[n] + "\n")
	}
	return b.String()
}

// writeOwner writes runtime.toml and roles.toml with only the owner-required keys.
func writeOwner(t *testing.T, home string, roleExtra map[string]string) {
	t.Helper()
	write(t, home, RuntimeFile, "secrets_dir = \"/srv/example/secrets\"\n[parallel]\nworkers = 2\n[sandbox]\nsrt_path = \"/srv/example/srt\"\nnode_dir = \"/srv/example/node\"\nread_paths = [\"/srv/example/go\"]\ndeny_roots = [\"/srv/example/ownerhome\"]\n[session_git]\nname = \"foreman\"\nemail = \"foreman@users.noreply.example.com\"\n")
	write(t, home, RolesFile, rolesText(roleExtra))
}

func TestConfigRoleModelDefaults(t *testing.T) {
	e := Defaults() // no files at all
	want := map[string]string{
		"coder": "sonnet", "reviewer": "opus", "intake": "sonnet",
		"planner": "opus", "rescuer": "opus",
	}
	for role, model := range want {
		if got := e.Roles[role].Model; got != model {
			t.Errorf("role %s model = %q, want %q", role, got, model)
		}
	}
	if e.Roles["coder"].Model == e.Roles["reviewer"].Model {
		t.Error("coder and reviewer must default to different models (D-040)")
	}
	c := e.Roles["coder"]
	if !c.Advisor || c.AdvisorModel != "opus" || c.RetryUpgradeModel != "none" || e.CoderRetryUpgrade() != "" {
		t.Errorf("coder advisor/upgrade defaults: %+v", c)
	}
	if got := e.Models()["coder"]; got != "sonnet" {
		t.Errorf("Models()[coder] = %q", got)
	}

	// An override changes only the named field; everything else keeps defaults.
	home := t.TempDir()
	writeOwner(t, home, map[string]string{"reviewer": "model = \"claude-opus-5-5\"", "coder": "advisor = false"})
	e, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if e.Roles["reviewer"].Model != "claude-opus-5-5" || e.Roles["reviewer"].Timeout != Duration(30*time.Minute) {
		t.Errorf("reviewer = %+v", e.Roles["reviewer"])
	}
	if e.Roles["coder"].Advisor || e.Roles["coder"].Model != "sonnet" || e.Roles["coder"].AdvisorModel != "opus" {
		t.Errorf("coder = %+v", e.Roles["coder"])
	}
}

// D-220: the coder's retry upgrade is off by default ("none") and a model name
// switches it on.
func TestCoderRetryUpgradeSwitch(t *testing.T) {
	e := &Effective{Roles: map[string]Role{"coder": {RetryUpgradeModel: "none"}}}
	if got := e.CoderRetryUpgrade(); got != "" {
		t.Errorf("none gives %q, want no upgrade", got)
	}
	e.Roles["coder"] = Role{RetryUpgradeModel: "opus"}
	if got := e.CoderRetryUpgrade(); got != "opus" {
		t.Errorf("opus gives %q", got)
	}
}

func TestConfigSchemaRejectsBadInput(t *testing.T) {
	cases := []struct {
		name, rel, body, wantSub string
	}{
		{"unknown notify key", NotifyFile, "chat = 5\n", `unknown key "chat"`},
		{"quiet window half set", NotifyFile, "quiet_start = \"22:00\"\n", "set together"},
		{"quiet time not HH:MM", NotifyFile, "quiet_start = \"10pm\"\nquiet_end = \"07:00\"\n", "not HH:MM"},
		{"unknown time zone", NotifyFile, "timezone = \"Mars/Base\"\n", "not a time zone"},
		{"unknown runtime key", RuntimeFile, "workerz = 3\n", `unknown key "workerz"`},
		{"unknown nested key", RuntimeFile, "[limits]\ncheck_fial = 3\n", "limits.check_fial"},
		{"wrong type", RuntimeFile, "[parallel]\nworkers = \"many\"\n", "workers"},
		{"out of range", RuntimeFile, "[parallel]\nworkers = 100\n", "parallel.workers: 100 out of range"},
		{"relative secrets dir", RuntimeFile, "secrets_dir = \"secrets\"\n", "secrets_dir: must be an absolute path"},
		{"warn below floor", RuntimeFile, "[resources]\nmodel_quota_floor_percent = 50\nmodel_quota_warn_percent = 20\n", "must not be below"},
		{"api listen not loopback", RuntimeFile, "[api]\nlisten = \"example.com\x3a27740\"\n", "api.listen: host \"example.com\" is not loopback"},
		{"api listen no port", RuntimeFile, "[api]\nlisten = \"127.0.0.1\"\n", "api.listen"},
		{"toml syntax", RuntimeFile, "[parallel\n", "runtime.toml"},
		{"unknown role", RolesFile, "[role.wizard]\nmodel = \"opus\"\n", `unknown role "wizard"`},
		{"unknown role key", RolesFile, "[role.coder]\ntemperature = 1\n", "role.coder.temperature"},
		{"bad effort", RolesFile, "[role.coder]\neffort = \"turbo\"\n", "role.coder.effort"},
		{"bad cache ttl", RolesFile, "[role.reviewer]\ncache_ttl = \"10m\"\n", "role.reviewer.cache_ttl"},
		{"bad model", RolesFile, "[role.coder]\nmodel = \"bad model!\"\n", "role.coder.model"},
		{"bad duration", RolesFile, "[role.coder]\ntimeout = \"soon\"\n", "invalid duration"},
		{"timeout too small", RolesFile, "[role.coder]\ntimeout = \"1s\"\n", "role.coder.timeout"},
		{"advisor without model", RolesFile, "[role.planner]\nadvisor = true\n", "role.planner.advisor_model"},
		{"project needs repo", "projects/p.toml", "default_branch = \"main\"\n", "repo_path: required"},
		{"project relative repo", "projects/p.toml", "repo_path = \"rel\"\n", "repo_path: must be an absolute"},
		{"tracking without branch", "projects/p.toml", "repo_path = \"/r\"\ntracking_only = true\n", "tracked_branch: required when tracking_only"},
		{"branch without tracking", "projects/p.toml", "repo_path = \"/r\"\ntracked_branch = \"dev/v1\"\n", "tracked_branch: only meaningful with tracking_only"},
		{"project bad regex", "projects/p.toml", "repo_path = \"/r\"\npii_mask = [\"(\"]\n", "pii_mask[0]"},
		{"project bad repo slug", "projects/p.toml", "repo_path = \"/r\"\ngithub_repo = \"nope\"\n", "github_repo"},
		{"project unknown key", "projects/p.toml", "repo_path = \"/r\"\ntoken = \"abc\"\n", `unknown key "token"`},
		{"project bad db", "projects/p.toml", "repo_path = \"/r\"\n[[database]]\nname = \"a\"\nkind = \"oracle\"\npath = \"/x\"\n", "database[0].kind"},
		{"project db credentials", "projects/p.toml", "repo_path = \"/r\"\n[[database]]\nname = \"a\"\nkind = \"postgres\"\npath = \"postgres://u:" + "pw@h/db\"\n", "database[0].path"},
		{"project dup service", "projects/p.toml", "repo_path = \"/r\"\n[[service]]\nname = \"a\"\n[[service]]\nname = \"a\"\n", "duplicate service"},
		{"project empty argv", "projects/p.toml", "repo_path = \"/r\"\nl0 = [[]]\n", "l0[0]"},
		{"project l0 budget", "projects/p.toml", "repo_path = \"/r\"\n[l0_budget]\ngomaxprocs = 0\n", "l0_budget.gomaxprocs"},
		{"project bad name", "projects/Bad Name.toml", "repo_path = \"/r\"\n", "not a configuration file"},
		{"stray file", "notes.toml", "", "not a configuration file"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := ValidateFile(c.rel, []byte(c.body))
			if err == nil || !strings.Contains(err.Error(), c.wantSub) {
				t.Fatalf("err = %v, want substring %q", err, c.wantSub)
			}
			if !strings.Contains(err.Error(), strings.TrimPrefix(c.rel, "")) && c.name != "project bad name" {
				t.Errorf("error does not name the file: %v", err)
			}
		})
	}
}

func TestConfigLoadProject(t *testing.T) {
	home := t.TempDir()
	writeOwner(t, home, nil)
	write(t, home, "projects/demo.toml", `
repo_path = "/work/demo"
github_repo = "someone/demo"
default_branch = "main"
pii_mask = ["\\b\\d{11}\\b"]
l0 = [["go", "vet", "./..."], ["go", "test", "./..."]]

[[service]]
name = "api"
log_path = "/var/log/demo/api.log"

[[database]]
name = "main"
kind = "sqlite"
path = "/data/demo.db"

[l0_budget]
timeout = "90s"

[access]
r1_declared = ["dev-db"]

[prod]
sql_ro = true
rows_max = 200
`)
	e, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	p := e.Projects["demo"]
	if p.Name != "demo" || p.DefaultBranch != "main" || len(p.L0) != 2 || len(p.Services) != 1 {
		t.Fatalf("project = %+v", p)
	}
	if p.L0Budget.Timeout.D() != 90*time.Second || p.L0Budget.GoMaxProcs != 2 {
		t.Errorf("budget = %+v (only timeout overridden)", p.L0Budget)
	}
	if !p.Prod.SQLReadOnly || p.Prod.RowsMax != 200 {
		t.Errorf("prod = %+v", p.Prod)
	}
}

func TestConfigLoadReportsAllProblems(t *testing.T) {
	home := t.TempDir()
	write(t, home, RuntimeFile, "bogus = 1\n")
	write(t, home, RolesFile, "[role.coder]\neffort = \"x\"\n")
	write(t, home, "projects/a.toml", "")
	write(t, home, "projects/README.md", "")
	_, err := Load(home)
	if err == nil {
		t.Fatal("want error")
	}
	for _, s := range []string{"runtime.toml", "roles.toml", "projects/a.toml", "projects/README.md"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error lacks %s: %v", s, err)
		}
	}
}

// test:l0-memory-limit-rejected (D-195): the L0 memory limit is gone; a project file that
// still sets it is refused with a message that names the decision, not silently ignored.
func TestL0MemoryLimitRejected(t *testing.T) {
	err := ValidateFile("projects/p.toml", []byte("repo_path = \"/r\"\n[l0_budget]\ntimeout = \"90s\"\nmemory_mb = 2048\n"))
	if err == nil || !strings.Contains(err.Error(), "l0_budget.memory_mb") || !strings.Contains(err.Error(), "D-195") {
		t.Fatalf("err = %v, want the removed key named with D-195", err)
	}
	if err := ValidateFile("projects/p.toml", []byte("repo_path = \"/r\"\ngithub_repo = \"a/b\"\ndefault_branch = \"main\"\nl0 = [[\"go\", \"test\"]]\n[l0_budget]\ntimeout = \"90s\"\ngomaxprocs = 2\n")); err != nil {
		t.Fatalf("budget without the memory key rejected: %v", err)
	}
}
