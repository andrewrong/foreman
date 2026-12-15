package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

const workerFragment = `# a background worker
[services.worker]
way = "host"
repo = "acme/foreman"
build = ["true"]
artifacts = ["bin"]
run = ["./bin/worker"]

[services.worker.env]
GREETING = "hello"
`

const installFragment = `[services.tool]
way = "install"
repo = "acme/foreman"
artifacts = ["tool.py"]
install_dir = "/opt/tools/bin"
deploy = "auto"
`

// proposeService runs `foreman config propose-service` with the fragment in a
// file and returns the exit code and stderr.
func proposeService(t *testing.T, home, name, fragment string) (int, string) {
	t.Helper()
	t.Setenv("FOREMAN_HOME", home)
	f := filepath.Join(t.TempDir(), "frag.toml")
	if err := os.WriteFile(f, []byte(fragment), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code := run([]string{"config", "propose-service", name, "--file", f, "--reason", "owner wants a new service", "--by", "req-window"}, &out, &errb)
	return code, errb.String()
}

// test:config-propose-service-appends-validated-block (D-467): a fragment that
// holds one new [services.<name>] table (plus its env section) is validated
// with the keeper's decoder and queued whole; applying it appends the block
// verbatim and the result is the old config plus exactly this service.
func TestConfigProposeServiceAppendsValidatedBlock(t *testing.T) {
	home := keeperHome(t, appService)
	for name, frag := range map[string]string{"worker": workerFragment, "tool": installFragment} {
		if code, stderr := proposeService(t, home, name, frag); code != 0 {
			t.Fatalf("%s: exit %d stderr %q", name, code, stderr)
		}
	}
	reqs := inboxRequests(t, home)
	if len(reqs) != 2 {
		t.Fatalf("inbox %+v", reqs)
	}
	path := filepath.Join(home, "config", "services.toml")
	before, _ := os.ReadFile(path)
	for _, r := range reqs {
		e := r.Edit
		if e == nil || e.Proposer != "req-window" || !strings.Contains(e.Reason, "new service") {
			t.Fatalf("queued %+v", r)
		}
		frag := map[string]string{"worker": workerFragment, "tool": installFragment}[e.Service]
		if frag == "" || strings.TrimSpace(e.Block) != strings.TrimSpace(frag) {
			t.Fatalf("queued block for %q is %q", e.Service, e.Block)
		}
		after, err := services.ApplyEdit(string(before), *e)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(after, strings.TrimRight(string(before), "\n")) || !strings.HasSuffix(after, strings.TrimSpace(frag)+"\n") {
			t.Fatalf("block not appended verbatim to the old text:\n%s", after)
		}
		if all, err := services.Parse(home, after); err != nil || all[e.Service] == nil || all["web"] == nil {
			t.Fatalf("applied text: %v %v", all, err)
		}
	}
}

// test:config-propose-service-rejects-existing-name (D-467)
func TestConfigProposeServiceRejectsExistingName(t *testing.T) {
	home := keeperHome(t, appService)
	code, stderr := proposeService(t, home, "web", strings.ReplaceAll(workerFragment, "worker", "web"))
	if code == 0 || !strings.Contains(stderr, "web") || strings.Contains(stderr, "usage:") || len(inboxRequests(t, home)) != 0 {
		t.Fatalf("exit %d stderr %q inbox %d", code, stderr, len(inboxRequests(t, home)))
	}
}

// test:config-propose-service-rejects-other-tables (D-467)
func TestConfigProposeServiceRejectsOtherTables(t *testing.T) {
	home := keeperHome(t, appService)
	for name, frag := range map[string]string{
		"second service":  workerFragment + "\n[services.other]\nway = \"host\"\nrepo = \"acme/foreman\"\nbuild = [\"true\"]\nartifacts = [\"bin\"]\nrun = [\"./o\"]\n",
		"existing table":  workerFragment + "\n[services.web]\nboot = false\n",
		"unrelated table": workerFragment + "\n[runtime]\nx = 1\n",
		"no header":       "way = \"host\"\nrepo = \"acme/foreman\"\nbuild = [\"true\"]\nartifacts = [\"bin\"]\nrun = [\"./bin/worker\"]\n",
		"other name":      strings.ReplaceAll(workerFragment, "worker", "wrong"),
	} {
		code, stderr := proposeService(t, home, "worker", frag)
		if code == 0 || stderr == "" || strings.Contains(stderr, "usage:") {
			t.Errorf("%s: exit %d stderr %q", name, code, stderr)
		}
	}
	if n := len(inboxRequests(t, home)); n != 0 {
		t.Fatalf("a refused fragment reached the inbox: %d", n)
	}
}

// test:config-propose-service-rejects-invalid-install (D-467): every way is
// judged by the keeper's own decoder, way = "install" included (D-458).
func TestConfigProposeServiceRejectsInvalidInstall(t *testing.T) {
	home := keeperHome(t, appService)
	for name, frag := range map[string]string{
		"run on install":    strings.Replace(installFragment, "deploy = ", "run = [\"./x\"]\ndeploy = ", 1),
		"relative dir":      strings.Replace(installFragment, "/opt/tools/bin", "bin", 1),
		"no artifacts":      strings.Replace(installFragment, `artifacts = ["tool.py"]`+"\n", "", 1),
		"unknown key":       strings.Replace(installFragment, "deploy = ", "bogus = 1\ndeploy = ", 1),
		"secret-named env":  workerFragment + "API_TOKEN = \"x\"\n",
		"secret-like value": workerFragment + "CONF = \"/srv/secrets/db.env\"\n",
	} {
		svc := "tool"
		if strings.Contains(frag, "worker") {
			svc = "worker"
		}
		code, stderr := proposeService(t, home, svc, frag)
		if code == 0 || stderr == "" || strings.Contains(stderr, "usage:") {
			t.Errorf("%s: exit %d stderr %q", name, code, stderr)
		}
	}
	if n := len(inboxRequests(t, home)); n != 0 {
		t.Fatalf("a refused fragment reached the inbox: %d", n)
	}
}
