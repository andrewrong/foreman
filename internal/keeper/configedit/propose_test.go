package configedit

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

const baseTOML = `[services.web]
way = "host"
repo = "acme/app"
build = ["true"]
artifacts = ["bin"]
run = ["./bin/web"]
`

const workerBlock = `# a background worker
[services.worker]
way = "host"
repo = "acme/app"
build = ["true"]
artifacts = ["bin"]
run = ["./bin/worker"]

[services.worker.env]
MODE = "fast"
`

const installBlock = `[services.tool]
way = "install"
repo = "acme/app"
artifacts = ["tool.py"]
install_dir = "/opt/tools/bin"
deploy = "auto"
`

type owner struct {
	asks    []ask.Ask
	answers map[string]string
}

func (o *owner) Ask(_ context.Context, a ask.Ask) error { o.asks = append(o.asks, a); return nil }
func (o *owner) Answer(_ context.Context, id string) (string, error) {
	return o.answers[id], nil
}

func newHome(t *testing.T) (string, string) {
	t.Helper()
	home := t.TempDir()
	p := filepath.Join(home, "config", "services.toml")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(baseTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	return home, p
}

func newEditor(home, p string, o *owner, notices *[]string) *Editor {
	return &Editor{Home: home, Clock: clock.NewFake(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)), Owner: o,
		Notify:   func(f string, a ...any) { *notices = append(*notices, strings.TrimSpace(fmt.Sprintf(f, a...))) },
		Services: func() (map[string]*services.Service, error) { return services.Load(home, p) }}
}

func newSvc(name, block string) services.Edit {
	return services.Edit{Service: name, Block: block, Reason: "owner wants it", Proposer: "req-window"}
}

// test:config-propose-service-appends-validated-block (D-467): a fragment with
// one new [services.<name>] table (plus env) is judged with the keeper's
// decoder, and the proposal that comes out appends it verbatim to the old text.
func TestConfigProposeServiceAppendsValidatedBlock(t *testing.T) {
	t.Parallel()
	home, p := newHome(t)
	for name, frag := range map[string]string{"worker": workerBlock, "tool": installBlock} {
		var judged string
		id, err := Propose(home, newSvc(name, frag), func(after []byte) error { judged = string(after); return nil })
		if err != nil || !strings.HasPrefix(id, "ce-") {
			t.Fatalf("%s: %q %v", name, id, err)
		}
		if want := strings.TrimRight(baseTOML, "\n") + "\n\n" + strings.TrimSpace(frag) + "\n"; judged != want {
			t.Fatalf("%s: the judge saw:\n%s\nwant:\n%s", name, judged, want)
		}
	}
	if got, _ := os.ReadFile(p); string(got) != baseTOML {
		t.Fatalf("proposing wrote the live file:\n%s", got)
	}
}

// test:config-propose-service-rejects-existing-name (D-467)
func TestConfigProposeServiceRejectsExistingName(t *testing.T) {
	t.Parallel()
	home, _ := newHome(t)
	_, err := Propose(home, newSvc("web", strings.ReplaceAll(workerBlock, "worker", "web")), nil)
	if err == nil || !strings.Contains(err.Error(), "web") {
		t.Fatalf("err %v", err)
	}
}

// test:config-propose-service-rejects-other-tables (D-467)
func TestConfigProposeServiceRejectsOtherTables(t *testing.T) {
	t.Parallel()
	home, _ := newHome(t)
	for name, frag := range map[string]string{
		"second service":  workerBlock + "\n[services.other]\nway = \"host\"\nrepo = \"acme/app\"\nbuild = [\"true\"]\nartifacts = [\"bin\"]\nrun = [\"./o\"]\n",
		"existing table":  workerBlock + "\n[services.web]\nboot = false\n",
		"unrelated table": workerBlock + "\n[runtime]\nx = 1\n",
		"no header":       "way = \"host\"\nrepo = \"acme/app\"\nbuild = [\"true\"]\nartifacts = [\"bin\"]\nrun = [\"./bin/worker\"]\n",
		"other name":      strings.ReplaceAll(workerBlock, "worker", "wrong"),
	} {
		if id, err := Propose(home, newSvc("worker", frag), nil); err == nil {
			t.Errorf("%s: accepted as %s", name, id)
		}
	}
}

// test:config-propose-service-rejects-invalid-install (D-467): every way is
// judged by the keeper's own decoder, way = "install" included (D-458).
func TestConfigProposeServiceRejectsInvalidInstall(t *testing.T) {
	t.Parallel()
	home, _ := newHome(t)
	for name, frag := range map[string]string{
		"run on install":    strings.Replace(installBlock, "deploy = ", "run = [\"./x\"]\ndeploy = ", 1),
		"relative dir":      strings.Replace(installBlock, "/opt/tools/bin", "bin", 1),
		"no artifacts":      strings.Replace(installBlock, `artifacts = ["tool.py"]`+"\n", "", 1),
		"unknown key":       strings.Replace(installBlock, "deploy = ", "bogus = 1\ndeploy = ", 1),
		"secret-named env":  workerBlock + "API_TOKEN = \"x\"\n",
		"secret-like value": workerBlock + "CONF = \"/srv/secrets/db.env\"\n",
	} {
		svc := "tool"
		if strings.Contains(frag, "worker") {
			svc = "worker"
		}
		if id, err := Propose(home, newSvc(svc, frag), nil); err == nil {
			t.Errorf("%s: accepted as %s", name, id)
		}
	}
}

// test:config-propose-service-judged-and-shown-whole (D-467): the judge's
// verdict refuses the proposal, and a block too long to show whole in the
// owner's message is refused rather than approved unseen.
func TestConfigProposeServiceJudgedAndShownWhole(t *testing.T) {
	t.Parallel()
	home, _ := newHome(t)
	if _, err := Propose(home, newSvc("worker", workerBlock), func([]byte) error { return os.ErrInvalid }); err == nil {
		t.Fatal("the judge's refusal was ignored")
	}
	long := strings.Replace(workerBlock, `MODE = "fast"`, "MODE = \""+strings.Repeat("x", 3000)+"\"", 1)
	if _, err := Propose(home, newSvc("worker", long), nil); err == nil {
		t.Fatal("a block the owner cannot see whole was accepted")
	}
}

// test:config-propose-service-applied-through-keeper (D-467): the owner is
// shown the full block; after "apply" the file is the old text plus that block
// verbatim (old bytes in the backup), the services load sees it, nothing is
// restarted, and the audit and the notice say so.
func TestConfigProposeServiceAppliedThroughKeeper(t *testing.T) {
	t.Parallel()
	home, p := newHome(t)
	o, notices := &owner{answers: map[string]string{}}, []string(nil)
	ed := newEditor(home, p, o, &notices)
	ed.Restart = func(context.Context, *services.Service) { t.Error("a service was restarted") }
	ed.RestartKeep = func(context.Context, *services.Service) Result { t.Error("a service was restarted"); return Result{} }
	m, _ := ed.Services()
	ed.Open(context.Background(), "ce-n1", newSvc("worker", workerBlock), m)
	ed.Process(context.Background(), nil)
	if len(o.asks) != 1 || o.asks[0].Validate() != nil || !strings.Contains(o.asks[0].Text(), strings.TrimSpace(workerBlock)) {
		t.Fatalf("the owner was not shown the full block: %+v", o.asks)
	}
	if got, _ := os.ReadFile(p); string(got) != baseTOML {
		t.Fatalf("file changed before the owner answered:\n%s", got)
	}
	o.answers["keeper-config-ce-n1"] = "apply"
	if !ed.Process(context.Background(), nil) {
		t.Fatal("the file did not change")
	}
	if got, _ := os.ReadFile(p); string(got) != strings.TrimRight(baseTOML, "\n")+"\n\n"+strings.TrimSpace(workerBlock)+"\n" {
		t.Fatalf("file after apply:\n%s", got)
	}
	if got, _ := os.ReadFile(filepath.Join(home, "keeper", "configedits", "backups", "ce-n1-services.toml")); string(got) != baseTOML {
		t.Fatalf("backup:\n%s", got)
	}
	if m, err := ed.Services(); err != nil || m["worker"] == nil || m["worker"].Env["MODE"] != "fast" || m["web"] == nil {
		t.Fatalf("services after apply: %v %v", m, err)
	}
	if ph, out, _ := Outcome(home, "ce-n1"); ph != "done" || out != "applied" {
		t.Fatalf("state %q %q", ph, out)
	}
	log, _ := os.ReadFile(filepath.Join(home, "keeper", "config-edits.jsonl"))
	for _, step := range []string{`"proposed"`, `"approved"`, `"written"`, `"applied"`} {
		if !strings.Contains(string(log), step) {
			t.Errorf("audit lacks %s:\n%s", step, log)
		}
	}
	if n := strings.Join(notices, "\n"); !strings.Contains(n, "foreman deploy worker") {
		t.Fatalf("owner notices: %q", notices)
	}
}

// test:config-propose-service-refuses-stale-or-existing (D-467): a name that
// exists when the keeper opens the proposal is invalid; one that appeared after
// the owner was asked (hand edit) fails at apply without touching the file.
func TestConfigProposeServiceRefusesStaleOrExisting(t *testing.T) {
	t.Parallel()
	home, p := newHome(t)
	o, notices := &owner{answers: map[string]string{}}, []string(nil)
	ed := newEditor(home, p, o, &notices)
	m, _ := ed.Services()
	ed.Open(context.Background(), "ce-n2", newSvc("web", strings.ReplaceAll(workerBlock, "worker", "web")), m)
	if ph, out, _ := Outcome(home, "ce-n2"); ph != "done" || !strings.HasPrefix(out, "invalid") {
		t.Fatalf("existing name: %q %q", ph, out)
	}
	ed.Open(context.Background(), "ce-n3", newSvc("worker", workerBlock), m)
	ed.Process(context.Background(), nil)
	hand := baseTOML + "\n[services.worker]\nway = \"host\"\nrepo = \"acme/app\"\nbuild = [\"true\"]\nartifacts = [\"bin\"]\nrun = [\"./bin/other\"]\n"
	if err := os.WriteFile(p, []byte(hand), 0o600); err != nil {
		t.Fatal(err)
	}
	o.answers["keeper-config-ce-n3"] = "apply"
	ed.Process(context.Background(), nil)
	if got, _ := os.ReadFile(p); string(got) != hand {
		t.Fatalf("file changed on a stale proposal:\n%s", got)
	}
	if ph, out, _ := Outcome(home, "ce-n3"); ph != "done" || !strings.HasPrefix(out, "failed") {
		t.Fatalf("stale: %q %q", ph, out)
	}
}
