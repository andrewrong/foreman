package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

// test:env-move-queues-from-cli (D-461): env-split queues a move request after
// planning it against the services file; env-join on a service without an
// env_file is refused and nothing more is queued.
func TestEnvMoveQueuesFromCli(t *testing.T) {
	home := keeperHome(t, appService+"\n[services.web.env]\nA = \"1\"\n")
	t.Setenv("FOREMAN_HOME", home)
	var out, errb bytes.Buffer
	code := run([]string{"config", "env-split", "web", "--reason", "r", "--by", "w"}, &out, &errb)
	rs := inboxRequests(t, home)
	if code != 0 || len(rs) != 1 || rs[0].Edit.Move != "split" || rs[0].Edit.Service != "web" || rs[0].Edit.Proposer != "w" || !strings.Contains(out.String(), rs[0].ID) {
		t.Fatalf("exit %d %q inbox %+v out %q", code, errb.String(), rs, out.String())
	}
	out.Reset()
	errb.Reset()
	if code := run([]string{"config", "env-join", "web"}, &out, &errb); code != 1 || len(inboxRequests(t, home)) != 1 {
		t.Fatalf("join without env_file: exit %d %q", code, errb.String())
	}
}

// test:config-check-reports-env-file (D-461): the real `foreman config check`
// accepts a services file with env_file (also as a --services candidate in a
// temp dir, resolved against FOREMAN_HOME/config) and rejects a missing file and
// a service with both env and env_file, naming the problem.
func TestConfigCheckReportsEnvFile(t *testing.T) {
	home := keeperHome(t, appService+"env_file = \"env/web.env\"\n")
	t.Setenv("FOREMAN_HOME", home)
	check := func(args ...string) (int, string) {
		var out, errb bytes.Buffer
		code := run(append([]string{"config", "check"}, args...), &out, &errb)
		return code, out.String() + errb.String()
	}
	if code, msg := check(); code != 1 || !strings.Contains(msg, "env_file") {
		t.Fatalf("missing env file: exit %d %q", code, msg)
	}
	testkit.WriteFile(t, filepath.Join(home, "config", "env", "web.env"), "A=1\n")
	if code, msg := check(); code != 0 || !strings.Contains(msg, "config ok") {
		t.Fatalf("env_file service: exit %d %q", code, msg)
	}
	dir := t.TempDir()
	testkit.WriteFile(t, filepath.Join(dir, "cand.toml"), appService+"env_file = \"env/web.env\"\n")
	if code, msg := check("--services", filepath.Join(dir, "cand.toml")); code != 0 {
		t.Fatalf("candidate: exit %d %q", code, msg)
	}
	testkit.WriteFile(t, filepath.Join(dir, "both.toml"), appService+"env_file = \"env/web.env\"\nenv = { B = \"2\" }\n")
	if code, msg := check("--services", filepath.Join(dir, "both.toml")); code != 1 || !strings.Contains(msg, "exclusive") {
		t.Fatalf("both set: exit %d %q", code, msg)
	}
}
