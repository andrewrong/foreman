package main

import (
	"bytes"
	"encoding/json"
	"github.com/andrewrong/foreman/internal/cli/clitest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
)

func inboxRequests(t *testing.T, home string) []deploy.Request {
	t.Helper()
	ents, _ := os.ReadDir(filepath.Join(home, "keeper", "inbox"))
	var out []deploy.Request
	for _, e := range ents {
		var r deploy.Request
		raw, err := os.ReadFile(filepath.Join(home, "keeper", "inbox", e.Name()))
		if err == nil {
			err = json.Unmarshal(raw, &r)
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// test:config-propose-queues-edit (D-377): `foreman config propose` is how an
// AI window or session files a services edit. A valid proposal reaches the
// keeper's inbox with service, key, value, reason and proposer, and its id is
// printed; a secret-looking key, an unknown service or a missing reason
// queues nothing and exits non-zero with the reason.
func TestConfigProposeQueuesEdit(t *testing.T) {
	home := keeperHome(t, appService)
	t.Setenv("FOREMAN_HOME", home)
	var out, errb bytes.Buffer
	code := run([]string{"config", "propose", "web", "env.GREETING", "hello", "--reason", "owner wants a new greeting", "--by", "req-window"}, &out, &errb)
	if code != 0 {
		t.Fatalf("exit %d stderr %q", code, errb.String())
	}
	reqs := inboxRequests(t, home)
	if len(reqs) != 1 || reqs[0].Edit == nil {
		t.Fatalf("inbox %+v", reqs)
	}
	e := reqs[0].Edit
	if e.Service != "web" || e.Key != "env.GREETING" || e.Value != "hello" || e.Proposer != "req-window" || !strings.Contains(e.Reason, "greeting") {
		t.Fatalf("queued edit %+v", e)
	}
	if !strings.Contains(out.String(), reqs[0].ID) {
		t.Fatalf("the proposal id %q is not printed: %q", reqs[0].ID, out.String())
	}
	out.Reset()
	if code := run([]string{"config", "proposal", reqs[0].ID}, &out, &errb); code != 0 || !strings.Contains(out.String(), "pending") {
		t.Fatalf("proposal status before the keeper looked: exit %d %q", code, out.String())
	}
	for name, args := range map[string][]string{
		"secret key":      {"web", "env.API_TOKEN", "x", "--reason", "r"},
		"secret path":     {"web", "env.CONF", "/srv/secrets/db.env", "--reason", "r"},
		"unknown service": {"nope", "env.GREETING", "x", "--reason", "r"},
		"no reason":       {"web", "env.GREETING", "x"},
	} {
		errb.Reset()
		if code := run(append([]string{"config", "propose"}, args...), &out, &errb); code == 0 || errb.Len() == 0 {
			t.Errorf("%s: exit %d stderr %q", name, code, errb.String())
		}
	}
	if n := len(inboxRequests(t, home)); n != 1 {
		t.Fatalf("a refused proposal reached the inbox: %d requests", n)
	}
}

// test:config-check-judges-services-candidate (D-377): `foreman config check
// --services <file>` judges a candidate services file with the live projects
// and writes nothing into FOREMAN_HOME.
func TestConfigCheckJudgesServicesCandidate(t *testing.T) {
	home := keeperHome(t, appService)
	t.Setenv("FOREMAN_HOME", home)
	before := listTree(t, home)
	var out, errb bytes.Buffer
	if code := run([]string{"config", "check", "--services", clitest.WriteResult(t, appService+"\n[services.web.env]\nGREETING = \"hi\"\n")}, &out, &errb); code != 0 {
		t.Fatalf("valid candidate: exit %d %q", code, errb.String())
	}
	if code := run([]string{"config", "check", "--services", clitest.WriteResult(t, strings.Replace(appService, "acme/foreman", "acme/stranger", 1))}, &out, &errb); code == 0 || !strings.Contains(errb.String(), "stranger") {
		t.Fatalf("a service on a repo that is no project must fail: exit %d %q", code, errb.String())
	}
	if code := run([]string{"config", "check", "--services", clitest.WriteResult(t, "not = [toml")}, &out, &errb); code == 0 {
		t.Fatal("broken toml accepted")
	}
	if after := listTree(t, home); after != before {
		t.Fatalf("config check changed FOREMAN_HOME")
	}
}

// test:config-propose-service-queues-from-cli (D-467): the fragment is judged
// with the keeper's loader and queued whole (validation cases: configedit).
func TestConfigProposeServiceQueuesFromCli(t *testing.T) {
	home := keeperHome(t, appService)
	t.Setenv("FOREMAN_HOME", home)
	frag := "[services.worker]\nway = \"host\"\nrepo = \"acme/foreman\"\nbuild = [\"true\"]\nartifacts = [\"bin\"]\nrun = [\"./w\"]\n"
	var out, errb bytes.Buffer
	code := run([]string{"config", "propose-service", "worker", "--file", clitest.WriteResult(t, frag), "--reason", "r", "--by", "w"}, &out, &errb)
	if rs := inboxRequests(t, home); code != 0 || len(rs) != 1 || rs[0].Edit.Block != frag || rs[0].Edit.Proposer != "w" || !strings.Contains(out.String(), rs[0].ID) {
		t.Fatalf("exit %d %q inbox %+v out %q", code, errb.String(), rs, out.String())
	}
}
