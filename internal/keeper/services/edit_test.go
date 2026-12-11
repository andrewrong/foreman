package services

import (
	"strings"
	"testing"
)

const editBase = `# keeper declaration
[services.api]
way = "host"
repo = "acme/api"   # the repo
build = ["make"]
artifacts = ["bin"]
run = ["./bin/api"]
health = "http://127.0.0.1:8080/health"
settle_wait = "20s"  # long enough
keep = 5

[services.api.env]
LOG_LEVEL = "info"

[services.web]
way = "host"
repo = "acme/web"
build = ["make"]
artifacts = ["bin"]
run = ["./bin/web"]
`

func editMust(t *testing.T, e Edit) string {
	t.Helper()
	if e.Reason == "" {
		e.Reason = "because"
	}
	out, err := ApplyEdit(editBase, e)
	if err != nil {
		t.Fatalf("ApplyEdit(%+v): %v", e, err)
	}
	if err := CheckEdit("/h", editBase, out, e); err != nil {
		t.Fatalf("CheckEdit(%+v): %v\n%s", e, err, out)
	}
	return out
}

// test:config-edit-validates-keys (D-377): only non-secret scalar keys may be
// proposed; secret-looking env names, secret-referencing values and argv or
// identity keys are refused.
func TestConfigEditValidatesKeys(t *testing.T) {
	t.Parallel()
	ok := []Edit{
		{Key: "settle_wait", Value: "45s"}, {Key: "keep", Value: "7"}, {Key: "boot", Value: "false"},
		{Key: "env.LOG_LEVEL", Value: "debug"}, {Key: "health", Value: "http://127.0.0.1:9/h"},
	}
	for _, e := range ok {
		e.Service, e.Reason = "api", "r"
		if err := e.Validate(); err != nil {
			t.Errorf("%+v refused: %v", e, err)
		}
	}
	bad := []Edit{
		{Key: "env.API_TOKEN", Value: "x"}, {Key: "env.db_password", Value: "x"}, {Key: "env.SECRET_X", Value: "x"},
		{Key: "env.SSH_KEY", Value: "x"}, {Key: "env.AWS_CREDENTIALS", Value: "x"}, {Key: "env.KEEPER_SECRETS", Value: "x"},
		{Key: "env.LOG_LEVEL", Value: "conf/secrets/db.env"}, {Key: "env.DB_URL", Value: "user=u credential=1"},
		{Key: "env.BAD NAME", Value: "x"}, {Key: "env.FOO", Value: "a\nb"},
		{Key: "run", Value: "x"}, {Key: "build", Value: "x"}, {Key: "repo", Value: "evil/x"}, {Key: "way", Value: "docker"},
		{Key: "dir", Value: "/"}, {Key: "migrate", Value: "x"}, {Key: "busy_check", Value: "x"},
		{Key: "keep", Value: "-1"}, {Key: "keep", Value: "many"}, {Key: "boot", Value: "yes"},
	}
	for _, e := range bad {
		e.Service, e.Reason = "api", "r"
		if err := e.Validate(); err == nil {
			t.Errorf("%+v accepted", e)
		}
	}
	if (Edit{Service: "api", Key: "keep", Value: "1"}).Validate() == nil {
		t.Error("a proposal without a reason was accepted")
	}
}

// test:config-edit-changes-only-target (D-377): ApplyEdit changes one value
// and leaves comments, other keys and other services as they were.
func TestConfigEditChangesOnlyTarget(t *testing.T) {
	t.Parallel()
	out := editMust(t, Edit{Service: "api", Key: "settle_wait", Value: "45s"})
	want := strings.Replace(editBase, `settle_wait = "20s"  # long enough`, `settle_wait = "45s" # long enough`, 1)
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
	// a key that is not there yet is added to its own service only
	out = editMust(t, Edit{Service: "web", Key: "keep", Value: "9"})
	if !strings.Contains(out, "run = [\"./bin/web\"]\nkeep = 9\n") || strings.Count(out, "keep = ") != 2 {
		t.Fatalf("added key misplaced:\n%s", out)
	}
	// env: existing, new in the existing table, new table
	if o := editMust(t, Edit{Service: "api", Key: "env.LOG_LEVEL", Value: "debug"}); !strings.Contains(o, `LOG_LEVEL = "debug"`) {
		t.Fatalf("env not changed:\n%s", o)
	}
	if o := editMust(t, Edit{Service: "api", Key: "env.MODE", Value: "fast"}); !strings.Contains(o, "LOG_LEVEL = \"info\"\nMODE = \"fast\"") {
		t.Fatalf("env not added:\n%s", o)
	}
	o := editMust(t, Edit{Service: "web", Key: "env.MODE", Value: "fast"})
	if !strings.HasSuffix(o, "[services.web.env]\nMODE = \"fast\"\n") {
		t.Fatalf("env table not added:\n%s", o)
	}
	if _, err := ApplyEdit(editBase, Edit{Service: "nope", Key: "keep", Value: "1", Reason: "r"}); err == nil {
		t.Fatal("edited a service that is not declared")
	}
	// a value the declaration itself rejects is caught by the parse
	e := Edit{Service: "api", Key: "health", Value: "http://example.com/h", Reason: "r"}
	bad, err := ApplyEdit(editBase, e)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckEdit("/h", editBase, bad, e); err == nil {
		t.Fatal("a non-loopback health URL passed")
	}
	// a value that is not a single-line scalar cannot be edited safely
	multi := "[services.a]\nrepo = \"x/y\"\nrun = [\"a\"]\nkeep = [1,\n 2]\n"
	if _, err := ApplyEdit(multi, Edit{Service: "a", Key: "keep", Value: "3", Reason: "r"}); err == nil {
		t.Fatal("edited a multi-line value")
	}
}
