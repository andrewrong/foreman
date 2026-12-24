package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/andrewrong/foreman/internal/shorttmp"
	"github.com/andrewrong/foreman/internal/testkit"
)

const keeperRuntimeTOML = "secrets_dir = \"/srv/s\"\n[parallel]\nworkers = 1\n[sandbox]\nsrt_path = \"/srv/srt\"\nnode_dir = \"/srv/node\"\n" +
	"read_paths = [\"/srv/go\"]\ndeny_roots = [\"/srv/home\"]\n[session_git]\nname = \"fm\"\nemail = \"fm@users.noreply.example\"\n"

func shortHome(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp(shorttmp.TestRoot(), "fmk")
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
	testkit.WriteFiles(t, filepath.Join(home, "config"), files)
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
	if err := RequestDeploy(home, "nope", "", false); err == nil {
		t.Fatal("deploy of an undeclared service was queued")
	}
	if err := RequestDeploy(home, "web", "abc123", false); err != nil {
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

// test:restart-command-queues-keeper-restart (D-161, D-590): `foreman restart
// <service>` queues a restart request for the keeper, never a deploy or a
// signal; no name, -h and --help print usage and queue nothing.
func TestRestartCommandQueuesKeeperRestart(t *testing.T) {
	home := keeperHome(t, appService)
	t.Setenv("FOREMAN_HOME", home)
	inbox := filepath.Join(home, "keeper", "inbox")
	for _, args := range [][]string{{"restart"}, {"start"}, {"stop"}, {"restart", "--help"}, {"stop", "-h"}, {"config", "env-split", "--help"}, {"restart", "nope"}} {
		var out, errb bytes.Buffer
		if code, help := run(args, &out, &errb), strings.HasPrefix(args[len(args)-1], "-"); (code == 0) != help || !strings.Contains(out.String()+errb.String(), "foreman "+args[0]) || (len(args) == 1 && !strings.Contains(errb.String(), "<服务名>")) {
			t.Errorf("%v: code %d out %q err %q", args, code, out.String(), errb.String())
		}
	}
	var out, errb bytes.Buffer
	if ents, _ := os.ReadDir(inbox); len(ents) != 0 || run([]string{"restart", "foreman"}, &out, &errb) != 0 {
		t.Fatalf("inbox %v before the explicit restart, err %q", ents, errb.String())
	}
	ents, _ := os.ReadDir(inbox)
	raw, _ := os.ReadFile(filepath.Join(inbox, ents[0].Name()))
	if len(ents) != 1 || !strings.Contains(string(raw), `"restart":true`) || !strings.Contains(string(raw), `"service":"foreman"`) {
		t.Fatalf("inbox %v request: %s", ents, raw)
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
	holdKeeperLock(t, home)
	var out, errb bytes.Buffer
	if code := RunKeeper(context.Background(), home, &out, &errb); code != 1 || !strings.Contains(errb.String(), "keeper.lock") {
		t.Fatalf("second keeper: code %d, stderr %q", code, errb.String())
	}
}

// test:stop-command-queues-keeper-stop (D-208): `foreman stop|start` queue a
// request for the keeper (never a signal), refuse undeclared services, and
// refuse to stop foreman itself.
func TestStopCommandQueuesKeeperStop(t *testing.T) {
	home := keeperHome(t, appService)
	t.Setenv("FOREMAN_HOME", home)
	var out, errb bytes.Buffer
	if code := runStop([]string{"foreman"}, &out, &errb); code == 0 || !strings.Contains(errb.String(), "不能停止") {
		t.Fatalf("stop foreman: code %d err %q", code, errb.String())
	}
	if code := runStop([]string{"nope"}, &out, &errb); code == 0 {
		t.Fatal("stop of an undeclared service was queued")
	}
	if ents, _ := os.ReadDir(filepath.Join(home, "keeper", "inbox")); len(ents) != 0 {
		t.Fatalf("refused commands queued: %v", ents)
	}
	errb.Reset()
	if code := runStop([]string{"web"}, &out, &errb); code != 0 {
		t.Fatalf("stop web: code %d err %q", code, errb.String())
	}
	if code := runStart([]string{"web"}, &out, &errb); code != 0 {
		t.Fatalf("start web: code %d err %q", code, errb.String())
	}
	ents, _ := os.ReadDir(filepath.Join(home, "keeper", "inbox"))
	var all string
	for _, e := range ents {
		raw, _ := os.ReadFile(filepath.Join(home, "keeper", "inbox", e.Name()))
		all += string(raw)
	}
	if len(ents) != 2 || !strings.Contains(all, `"stop":true`) || !strings.Contains(all, `"start":true`) || !strings.Contains(all, `"service":"web"`) {
		t.Fatalf("inbox: %d files %s", len(ents), all)
	}
}

const externalService = `
[services.ollama]
way = "external"
run = ["/opt/ollama/bin/ollama", "serve"]
boot = true
`

// test:external-service-through-foreman-commands (D-357): an external service
// loads without a matching project repo, shows in `foreman status`, accepts
// stop/start/restart requests, and `foreman deploy` refuses it with the
// owner's message and queues nothing.
func TestExternalServiceThroughForemanCommands(t *testing.T) {
	home := keeperHome(t, externalService)
	all, err := loadKeeperServices(home)
	if err != nil || all["ollama"] == nil || all["ollama"].Repo != "" {
		t.Fatalf("load: %v %+v", err, all["ollama"])
	}
	if got := KeeperStatus(home); !strings.Contains(got, "ollama") || !strings.Contains(got, "外部") {
		t.Fatalf("status:\n%s", got)
	}
	t.Setenv("FOREMAN_HOME", home)
	var out, errb bytes.Buffer
	if code := runDeploy([]string{"ollama"}, &out, &errb); code == 0 ||
		!strings.Contains(errb.String(), "external services are not deployed; upgrade the program with its own package manager") {
		t.Fatalf("deploy: code %d out %q err %q", code, out.String(), errb.String())
	}
	if ents, _ := os.ReadDir(filepath.Join(home, "keeper", "inbox")); len(ents) != 0 {
		t.Fatalf("a refused deploy was queued: %v", ents)
	}
	for name, f := range map[string]func(string, string) error{"restart": RequestRestart, "stop": RequestStop, "start": RequestStart} {
		if err := f(home, "ollama"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if ents, _ := os.ReadDir(filepath.Join(home, "keeper", "inbox")); len(ents) != 3 {
		t.Fatalf("inbox: %v", ents)
	}
}

// holdKeeperLock takes the keeper's single-instance lock the way a running
// `foreman keeper` holds it, until the test ends.
func holdKeeperLock(t *testing.T, home string) {
	t.Helper()
	testkit.Mkdir(t, filepath.Join(home, "run"))
	lf, err := os.OpenFile(filepath.Join(home, "run", "keeper.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lf.Close() })
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
}
