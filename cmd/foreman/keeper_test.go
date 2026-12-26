package main

import (
	"bytes"
	"github.com/andrewrong/foreman/internal/cli/keepercmd"
	"github.com/andrewrong/foreman/internal/clock"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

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
	all, err := keepercmd.Services(home)
	if err != nil || all["ollama"] == nil || all["ollama"].Repo != "" {
		t.Fatalf("load: %v %+v", err, all["ollama"])
	}
	if got := keepercmd.Status(home, clock.NewFake(time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC))); !strings.Contains(got, "ollama") || !strings.Contains(got, "外部") {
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
	for name, f := range map[string]func(string, string) error{"restart": keepercmd.RequestRestart, "stop": keepercmd.RequestStop, "start": keepercmd.RequestStart} {
		if err := f(home, "ollama"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if ents, _ := os.ReadDir(filepath.Join(home, "keeper", "inbox")); len(ents) != 3 {
		t.Fatalf("inbox: %v", ents)
	}
}
