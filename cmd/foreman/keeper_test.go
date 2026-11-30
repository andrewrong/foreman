package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const keeperRuntimeTOML = "secrets_dir = \"/srv/s\"\n[parallel]\nworkers = 1\n[sandbox]\nsrt_path = \"/srv/srt\"\nnode_dir = \"/srv/node\"\n" +
	"read_paths = [\"/srv/go\"]\ndeny_roots = [\"/srv/home\"]\n[session_git]\nname = \"fm\"\nemail = \"fm@users.noreply.example\"\n"

func shortHome(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "fmk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	home, err := filepath.EvalSymlinks(d)
	if err != nil {
		t.Fatal(err)
	}
	return home
}

func writeConfig(t *testing.T, home string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(home, "config", filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func keeperHome(t *testing.T, servicesTOML string) string {
	t.Helper()
	home := shortHome(t)
	files := map[string]string{
		"runtime.toml": keeperRuntimeTOML, "roles.toml": leakRolesTOML,
		"projects/foreman.toml": "repo_path = \"/srv/foreman\"\ngithub_repo = \"acme/foreman\"\ndefault_branch = \"dev/v1\"\nl0 = [[\"true\"]]\n",
	}
	if servicesTOML != "" {
		files["services.toml"] = servicesTOML
	}
	writeConfig(t, home, files)
	return home
}

const appService = `
[services.web]
way = "host"
repo = "acme/foreman"
build = ["true"]
artifacts = ["bin"]
run = ["./bin/web"]
`

func TestKeeperServicesMustBeProjects(t *testing.T) {
	t.Parallel()
	home := keeperHome(t, strings.Replace(appService, "acme/foreman", "acme/stranger", 1))
	if _, err := loadKeeperServices(home); err == nil || !strings.Contains(err.Error(), "not a foreman project") {
		t.Fatalf("err = %v", err)
	}
}

func TestKeeperDeployRequestAndStatus(t *testing.T) {
	t.Parallel()
	home := keeperHome(t, appService)
	if err := RequestDeploy(home, "nope", ""); err == nil {
		t.Fatal("deploy of an undeclared service was queued")
	}
	if err := RequestDeploy(home, "web", "abc123"); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(filepath.Join(home, "keeper", "inbox"))
	if len(ents) != 1 {
		t.Fatalf("inbox: %v", ents)
	}
	got := KeeperStatus(home)
	for _, want := range []string{"web", "foreman", "未部署"} { // foreman is built in
		if !strings.Contains(got, want) {
			t.Errorf("status lacks %q:\n%s", want, got)
		}
	}
}

// test:restart-command-queues-keeper-restart (D-161): `foreman restart` queues
// a restart request for the keeper (foreman by default), never a deploy and
// never a signal, and refuses a service that is not declared.
func TestRestartCommandQueuesKeeperRestart(t *testing.T) {
	home := keeperHome(t, appService)
	if err := RequestRestart(home, "nope"); err == nil {
		t.Fatal("restart of an undeclared service was queued")
	}
	t.Setenv("FOREMAN_HOME", home)
	var out, errb bytes.Buffer
	if code := runRestart(nil, &out, &errb); code != 0 || !strings.Contains(out.String(), "foreman") {
		t.Fatalf("code %d out %q err %q", code, out.String(), errb.String())
	}
	ents, _ := os.ReadDir(filepath.Join(home, "keeper", "inbox"))
	if len(ents) != 1 {
		t.Fatalf("inbox: %v", ents)
	}
	raw, _ := os.ReadFile(filepath.Join(home, "keeper", "inbox", ents[0].Name()))
	if !strings.Contains(string(raw), `"restart":true`) || !strings.Contains(string(raw), `"service":"foreman"`) {
		t.Fatalf("request: %s", raw)
	}
}

// test:keeper-self-declared-over-http (D-140): the built-in foreman service
// takes its health and lifecycle URLs from runtime.toml api.listen like any
// service declares them, and has no busy_check.
func TestKeeperSelfDeclaredOverHttp(t *testing.T) {
	t.Parallel()
	home := keeperHome(t, "")
	all, err := loadKeeperServices(home)
	if err != nil {
		t.Fatal(err)
	}
	self := all["foreman"]
	if self == nil || self.Health != "http://127.0.0.1:27740/health" || self.Lifecycle != "http://127.0.0.1:27740/lifecycle" || len(self.BusyCheck) != 0 {
		t.Fatalf("default declaration: %+v", self)
	}
	writeConfig(t, home, map[string]string{"runtime.toml": keeperRuntimeTOML + "[api]\nlisten = \"127.0.0.1:9123\"\n"})
	all, err = loadKeeperServices(home)
	if err != nil {
		t.Fatal(err)
	}
	if got := all["foreman"].Health; got != "http://127.0.0.1:9123/health" {
		t.Fatalf("health with api.listen set: %s", got)
	}
}

func TestKeeperIsSingleInstance(t *testing.T) {
	t.Parallel()
	home := keeperHome(t, appService)
	if err := os.MkdirAll(filepath.Join(home, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	held, err := os.OpenFile(filepath.Join(home, "run", "keeper.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := RunKeeper(context.Background(), home, &out, &errb); code != 1 || !strings.Contains(errb.String(), "keeper.lock") {
		t.Fatalf("second keeper: code %d, stderr %q", code, errb.String())
	}
}
