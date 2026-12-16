package services

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// test:check-config-defaults-and-overrides (D-480): a service that declares no
// [services.<svc>.check] table gets every checker on, the default error
// pattern, no quiet check and the service directory as its data directory; the table
// overrides each of them, on host, docker and external services alike.
func TestCheckConfigDefaultsAndOverrides(t *testing.T) {
	t.Parallel()
	all, err := Parse("/h", `
[services.web]
way = "docker"
repo = "acme/web"

[services.web2]
way = "docker"
repo = "acme/web2"
[services.web2.check]
off = ["error_spike", "disk_growth"]
error_pattern = "(?i)oops"
quiet_after = "30m"
data_dir = "state"

[services.ext]
way = "external"
run = ["/bin/ext"]
[services.ext.check]
data_dir = "/srv/ext-data"
`)
	if err != nil {
		t.Fatal(err)
	}
	web := all["web"].Check
	for _, name := range []string{"health_fail", "error_spike", "disk_growth", "quiet"} {
		if !web.Enabled(name) {
			t.Errorf("%s is off by default", name)
		}
	}
	for line, want := range map[string]bool{"2026 ERROR boom": true, "panic: x": true, "Fatal": true, "errors=0": false, "terror": false} {
		if got := web.ErrorRe.MatchString(line); got != want {
			t.Errorf("default pattern on %q = %v, want %v", line, got, want)
		}
	}
	if web.QuietAfter != 0 || web.DataDir != "/h/services/web" {
		t.Errorf("defaults: quiet %v data %q", web.QuietAfter, web.DataDir)
	}
	w2 := all["web2"].Check
	if w2.Enabled("error_spike") || w2.Enabled("disk_growth") || !w2.Enabled("health_fail") || !w2.Enabled("quiet") {
		t.Errorf("off = [error_spike, disk_growth] left %+v enabled", w2.Off)
	}
	if !w2.ErrorRe.MatchString("an OOPS") || w2.ErrorRe.MatchString("error") || w2.QuietAfter != 30*time.Minute || w2.DataDir != filepath.Join("/h/services/web2", "state") {
		t.Errorf("overrides: %+v", w2)
	}
	if got := all["ext"].Check.DataDir; got != "/srv/ext-data" {
		t.Errorf("an absolute data_dir is kept: %q", got)
	}
}

// test:check-config-rejects-bad-values (D-480): an unknown checker name, a
// pattern that does not compile, a quiet_after that is not a positive
// duration, a data_dir that leaves the service directory, and the process
// keys on an install service (it has no log to read) are validation errors
// that name the key.
func TestCheckConfigRejectsBadValues(t *testing.T) {
	t.Parallel()
	const web = "[services.web]\nway = \"docker\"\nrepo = \"acme/web\"\n[services.web.check]\n"
	for _, c := range []struct{ name, toml, want string }{
		{"unknown checker", web + `off = ["bogus"]`, `check.off "bogus" is not one of health_fail, error_spike, disk_growth, quiet`},
		{"bad pattern", web + `error_pattern = "("`, "check.error_pattern"},
		{"bad duration", web + `quiet_after = "soon"`, `quiet_after "soon" is not a positive duration`},
		{"zero duration", web + `quiet_after = "0s"`, `quiet_after "0s" is not a positive duration`},
		{"escaping data dir", web + `data_dir = "../other"`, `check.data_dir "../other" must stay inside the service directory`},
		{"unknown key", web + `loud = true`, "unknown key services.web.check.loud"},
		{"install has no log", "[services.t]\nway = \"install\"\nrepo = \"acme/t\"\nartifacts = [\"t\"]\ninstall_dir = \"/opt/t\"\n[services.t.check]\nquiet_after = \"1h\"", "check.quiet_after and check.error_pattern need a process"},
	} {
		_, err := Parse("/h", c.toml)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %v, want it to contain %q", c.name, err, c.want)
		}
	}
}
