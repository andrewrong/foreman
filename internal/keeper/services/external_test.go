package services

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const externalOK = `
[services.ollama]
way = "external"
run = ["/opt/ollama/bin/ollama", "serve"]
env = { OLLAMA_HOST = "127.0.0.1:11434" }
health = "http://127.0.0.1:11434/api/version"
boot = true
dir = "/srv/ollama"
restart_unhealthy = "2m"
`

// test:external-way-accepts-host-fields-only (D-357): a no-repo service is
// declared with run, env, health, boot, dir and restart_unhealthy alone, and
// every default a host service gets for supervision is filled.
func TestExternalWayAcceptsHostFieldsOnly(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	all, err := Parse(home, externalOK)
	if err != nil {
		t.Fatal(err)
	}
	s := all["ollama"]
	if s == nil || s.Way != "external" || !s.External() {
		t.Fatalf("service: %+v", s)
	}
	if got := strings.Join(s.Run, " "); got != "/opt/ollama/bin/ollama serve" || s.Env["OLLAMA_HOST"] != "127.0.0.1:11434" ||
		s.Health != "http://127.0.0.1:11434/api/version" || !s.Boot || s.Dir != "/srv/ollama" || s.Repo != "" {
		t.Fatalf("fields: %+v", s)
	}
	if s.RestartUnhealthy != 2*time.Minute || s.SettleOK != DefaultSettleOK || s.SettleWait != DefaultSettleWait || s.LogMax != DefaultLogMax {
		t.Fatalf("defaults: unhealthy %v settleOK %d wait %v logmax %d", s.RestartUnhealthy, s.SettleOK, s.SettleWait, s.LogMax)
	}
	d, err := Parse(home, "[services.x]\nway = \"external\"\nrun = [\"x\"]\n")
	if err != nil || d["x"].Dir != filepath.Join(home, "services", "x") || d["x"].Boot {
		t.Fatalf("minimal: %v %+v", err, d["x"])
	}
}

// test:external-way-rejects-repo-and-deploy-fields (D-357): any repo, build,
// artifacts, deploy or other release-related field is a validation error that
// names the field and says what an external service takes.
func TestExternalWayRejectsRepoAndDeployFields(t *testing.T) {
	t.Parallel()
	for _, line := range []string{
		`repo = "acme/ollama"`, `build = ["make"]`, `artifacts = ["bin"]`, `deploy = "auto"`,
		`deploy_paths = ["a/"]`, `deploy_hold_paths = ["db/"]`, `lifecycle = "http://127.0.0.1:1/l"`,
		`busy_check = ["true"]`, `migrate = ["m"]`, `migrate_paths = ["m/"]`, `exclusive = true`,
		`stop_grace = "1m"`, `keep = 3`, `share_build = true`, `ci_workflows = ["test"]`,
		`settle_wait = "1m"`, `deploy_window = "01:00-02:00"`,
	} {
		key, _, _ := strings.Cut(line, " ")
		_, err := Parse("/h", "[services.o]\nway = \"external\"\nrun = [\"x\"]\n"+line+"\n")
		if err == nil {
			t.Errorf("%s accepted on an external service", key)
			continue
		}
		for _, want := range []string{"service o:", "external", key, "only run, env, health, boot, dir and restart_unhealthy"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: error %q lacks %q", key, err, want)
			}
		}
	}
	if _, err := Parse("/h", "[services.o]\nway = \"external\"\n"); err == nil || !strings.Contains(err.Error(), "run is empty") {
		t.Errorf("external without run: %v", err)
	}
	if _, err := Parse("/h", "[services.o]\nway = \"external\"\nrun = [\"x\"]\nhealth = \"http://example.com/h\"\n"); err == nil || !strings.Contains(err.Error(), "127.0.0.1 or localhost") {
		t.Errorf("external with a remote health URL: %v", err)
	}
}

// test:external-service-needs-no-project-repo (D-357): the rule that a service
// repo is a foreman project does not apply to an external service; every other
// way keeps requiring one.
func TestExternalServiceNeedsNoProjectRepo(t *testing.T) {
	t.Parallel()
	all, err := Parse("/h", externalOK+"\n[services.web]\nway = \"host\"\nrepo = \"acme/stranger\"\nbuild = [\"true\"]\nartifacts = [\"bin\"]\nrun = [\"./bin/web\"]\n")
	if err != nil {
		t.Fatal(err)
	}
	err = CheckRepos(all, []string{"acme/app"})
	if err == nil || !strings.Contains(err.Error(), "service web: repo acme/stranger is not a foreman project") || strings.Contains(err.Error(), "ollama") {
		t.Fatalf("CheckRepos: %v", err)
	}
	if _, err := Parse("/h", "[services.web]\nway = \"host\"\nbuild = [\"true\"]\nartifacts = [\"bin\"]\nrun = [\"x\"]\n"); err == nil || !strings.Contains(err.Error(), "is not owner/name") {
		t.Fatalf("host without repo: %v", err)
	}
	if err := CheckRepos(map[string]*Service{"ollama": all["ollama"]}, nil); err != nil {
		t.Fatalf("external alone: %v", err)
	}
}
