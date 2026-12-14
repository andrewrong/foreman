package schema

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestProdConfigValidates drives PR-17: the project file's database access,
// dsn_from, http_allow and prod keys are checked at load.
func TestProdConfigValidates(t *testing.T) {
	const head = "repo_path = \"/r\"\ngithub_repo = \"someone/demo\"\ndefault_branch = \"main\"\nl0 = [[\"true\"]]\n"
	cases := []struct{ name, body, wantSub string }{
		{"access missing", "[[database]]\nname = \"a\"\nkind = \"sqlite\"\npath = \"/x.db\"\n", "database[0].access"},
		{"access invalid", "[[database]]\nname = \"a\"\nkind = \"sqlite\"\npath = \"/x.db\"\naccess = \"rwx\"\n", "database[0].access"},
		{"postgres without dsn_from", "[[database]]\nname = \"a\"\nkind = \"postgres\"\naccess = \"ro\"\n", "database[0].dsn_from"},
		{"sqlite with dsn_from", "[[database]]\nname = \"a\"\nkind = \"sqlite\"\npath = \"/x.db\"\naccess = \"ro\"\ndsn_from = { dir = \"/s\", file = \"a.env\", key = \"K\" }\n", "database[0].dsn_from"},
		{"sqlite without path", "[[database]]\nname = \"a\"\nkind = \"sqlite\"\naccess = \"ro\"\n", "database[0].path"},
		{"dsn_from relative dir", "[[database]]\nname = \"a\"\nkind = \"postgres\"\naccess = \"ro\"\ndsn_from = { dir = \"s\", file = \"a.env\", key = \"K\" }\n", "database[0].dsn_from.dir"},
		{"dsn_from file with separator", "[[database]]\nname = \"a\"\nkind = \"postgres\"\naccess = \"ro\"\ndsn_from = { dir = \"/s\", file = \"../a.env\", key = \"K\" }\n", "database[0].dsn_from.file"},
		{"dsn_from key empty", "[[database]]\nname = \"a\"\nkind = \"postgres\"\naccess = \"ro\"\ndsn_from = { dir = \"/s\", file = \"a.env\" }\n", "database[0].dsn_from.key"},
		{"http_allow remote host", "[[prod.http_allow]]\nname = \"h\"\nurl = \"http://example.com/health\"\n", "prod.http_allow[0].url"},
		{"http_allow duplicates a service", "[[service]]\nname = \"api\"\nlog_path = \"/l\"\n[[prod.http_allow]]\nname = \"api\"\nurl = \"http://127.0.0.1:1/x\"\n", "prod.http_allow[0].name"},
		{"lines_max out of range", "[prod]\nlines_max = 0\n", "prod.lines_max"},
		{"sql_timeout out of range", "[prod]\nsql_timeout = \"0s\"\n", "prod.sql_timeout"},
		{"removed key sql_ro", "[prod]\nsql_ro = true\n", `unknown key "prod.sql_ro"`},
		{"removed key rows_max", "[prod]\nrows_max = 5\n", `unknown key "prod.rows_max"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := ValidateFile("projects/p.toml", []byte(head+c.body))
			if err == nil || !strings.Contains(err.Error(), c.wantSub) {
				t.Fatalf("err = %v, want substring %q", err, c.wantSub)
			}
		})
	}

	home := t.TempDir()
	writeOwner(t, home, nil)
	write(t, home, "projects/demo.toml", head+`
[[service]]
name = "api"
log_path = "/var/log/demo/api.log"

[[database]]
name = "main"
kind = "sqlite"
path = "/data/demo.db"
access = "ro"

[[database]]
name = "pg"
kind = "postgres"
access = "rw"
dsn_from = { dir = "/srv/svc/secrets", file = "demo.env", key = "DATABASE_URL" }

[[prod.http_allow]]
name = "metrics"
url = "http://localhost:`+"9100"+`/metrics"
`)
	e, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	p := e.Projects["demo"]
	if p.Prod.LinesMax != 2000 || p.Prod.SQLTimeout.D() != 10*time.Second {
		t.Errorf("prod defaults = %+v, want lines_max 2000 and sql_timeout 10s", p.Prod)
	}
	pg := p.Databases[1]
	if pg.Access != "rw" || pg.DSNFrom == nil || pg.DSNFrom.Key != "DATABASE_URL" || pg.DSNFrom.File != "demo.env" {
		t.Errorf("postgres database = %+v", pg)
	}
	if len(p.Prod.HTTPAllow) != 1 || p.Prod.HTTPAllow[0].Name != "metrics" {
		t.Errorf("http_allow = %+v", p.Prod.HTTPAllow)
	}
}

// TestProdSecretDirsLists is the input half of test:prod-session-denies-secret-dirs
// (PR-11): the directories a session must neither read nor write are secrets_dir
// and every project's dsn_from.dir, once each, existing ones only (the sandbox
// refuses a missing path).
func TestProdSecretDirsLists(t *testing.T) {
	root := t.TempDir()
	mk := func(name string) string {
		d := filepath.Join(root, name)
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		return d
	}
	secrets, svcA, svcB := mk("secrets"), mk("svc-a"), mk("svc-b")
	pg := func(dir string) Database { return Database{Name: "pg", Kind: "postgres", DSNFrom: &DSNFrom{Dir: dir}} }
	projects := map[string]Project{
		"one":   {Databases: []Database{pg(svcA), pg(svcA), {Name: "lite", Kind: "sqlite", Path: "/x.db"}}},
		"two":   {Databases: []Database{pg(svcB), pg(filepath.Join(root, "gone"))}},
		"track": {TrackingOnly: true, Databases: []Database{pg(svcA)}},
	}
	got := ProdSecretDirs(projects, secrets)
	want := []string{secrets, svcA, svcB}
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ProdSecretDirs = %v, want %v", got, want)
	}
}

// TestProdServiceContainerValidates drives D-432: a [[service]] has at most one
// of log_path and container (both is refused), and container is a plain docker name.
func TestProdServiceContainerValidates(t *testing.T) {
	const head = "repo_path = \"/r\"\ngithub_repo = \"someone/demo\"\ndefault_branch = \"main\"\nl0 = [[\"true\"]]\n"
	bad := []struct{ name, body, wantSub string }{
		{"both", "[[service]]\nname = \"a\"\nlog_path = \"/l\"\ncontainer = \"c\"\n", "service[0].container"},
		{"option-like", "[[service]]\nname = \"a\"\ncontainer = \"--privileged\"\n", "service[0].container"},
		{"space", "[[service]]\nname = \"a\"\ncontainer = \"a b\"\n", "service[0].container"},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			err := ValidateFile("projects/p.toml", []byte(head+c.body))
			if err == nil || !strings.Contains(err.Error(), c.wantSub) {
				t.Fatalf("err = %v, want substring %q", err, c.wantSub)
			}
		})
	}
	ok := head + "[[service]]\nname = \"a\"\ncontainer = \"math-trainer_1\"\n[[service]]\nname = \"b\"\nlog_path = \"/l\"\n[[service]]\nname = \"c\"\n" // c: neither, as before
	if err := ValidateFile("projects/p.toml", []byte(ok)); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}
