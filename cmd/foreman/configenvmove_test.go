package main

import (
	"bytes"
	"strings"
	"testing"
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
