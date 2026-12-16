package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/dockerway"
)

const dockerService = `
[services.web]
way = "docker"
repo = "acme/foreman"
settle_wait = "2s"
settle_every = "1s"
settle_ok = 1
`

// fakeDockerScript answers the few docker commands the keeper issues. It logs
// every call with the variables compose would read, and "creates" a running
// container from the directory of the last compose up.
const fakeDockerScript = `#!/bin/sh
echo "$* KEEPER_SECRETS=$KEEPER_SECRETS KEEPER_IMAGE=$KEEPER_IMAGE GREETING=$GREETING" >> "$FAKE_DOCKER_LOG"
case "$1" in
ps) [ -f "$FAKE_DOCKER_STATE" ] && echo web-1 ;;
inspect) [ -f "$FAKE_DOCKER_STATE" ] && echo "/web-1|running||0|$(cat "$FAKE_DOCKER_STATE")" ;;
image) exit 0 ;;
compose) [ "$GREETING" = boom ] && { echo "invalid GREETING=boom"; exit 1; }
	for a in "$@"; do case "$a" in up) pwd > "$FAKE_DOCKER_STATE" ;; stop) rm -f "$FAKE_DOCKER_STATE" ;; logs) echo "web-1  | hello logs" ;; esac; done ;;
esac
exit 0
`

// test:keeper-wires-docker-way (D-345): the keeper as `foreman keeper` builds
// it ships a docker service through the docker CLI found on PATH (a fake one
// here) with the runtime's secrets directory, and `foreman status` then shows
// the service as running at that version, from the container watch (D-472).
func TestKeeperWiresDockerWay(t *testing.T) {
	dk := newDockerKeeper(t, dockerService)
	home, k, clk, sha, logFile := dk.home, dk.k, dk.clk, dk.sha, dk.logFile
	if err := RequestDeploy(home, "web", "", false); err != nil {
		t.Fatal(err)
	}
	if err := k.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(logFile)
	rel := filepath.Join(home, "services", "web", "releases", sha)
	for _, want := range []string{
		"compose -p web --project-directory " + rel + " -f " + filepath.Join(rel, "compose.yaml") + " build",
		" up -d KEEPER_SECRETS=/srv/s KEEPER_IMAGE=web:" + sha[:7],
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("docker log lacks %q:\n%s", want, raw)
		}
	}
	clk.Advance(dockerway.DefaultWatchEvery) // D-472: the watch of the next poll fills in the container state
	if err := k.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	status := KeeperStatus(home)
	if !strings.Contains(status, "web") || !strings.Contains(status, sha[:8]) || !strings.Contains(status, "运行中") {
		t.Errorf("status:\n%s", status)
	}
}

// test:deploy-takeover-flag-queued (D-345): `foreman deploy <service> --takeover`
// queues a manual deploy with the takeover flag, in any position, and without
// the flag the request carries none.
func TestDeployTakeoverFlagQueued(t *testing.T) {
	home := keeperHome(t, dockerService)
	t.Setenv("FOREMAN_HOME", home)
	inbox := filepath.Join(home, "keeper", "inbox")
	last := func() string {
		ents, _ := os.ReadDir(inbox)
		if len(ents) == 0 {
			t.Fatal("nothing queued")
		}
		b, _ := os.ReadFile(filepath.Join(inbox, ents[len(ents)-1].Name()))
		for _, e := range ents {
			_ = os.Remove(filepath.Join(inbox, e.Name()))
		}
		return string(b)
	}
	for _, tc := range []struct {
		args     []string
		takeover bool
		sha      string
	}{
		{[]string{"web"}, false, ""},
		{[]string{"web", "--takeover"}, true, ""},
		{[]string{"--takeover", "web", "abc123"}, true, "abc123"},
	} {
		var out, errb bytes.Buffer
		if rc := runDeploy(tc.args, &out, &errb); rc != 0 {
			t.Fatalf("%v: rc %d: %s", tc.args, rc, errb.String())
		}
		got := last()
		if has := strings.Contains(got, `"takeover":true`); has != tc.takeover {
			t.Errorf("%v: takeover queued = %v, want %v: %s", tc.args, has, tc.takeover, got)
		}
		if !strings.Contains(got, `"manual":true`) || (tc.sha != "" && !strings.Contains(got, tc.sha)) {
			t.Errorf("%v: request %s", tc.args, got)
		}
	}
}
