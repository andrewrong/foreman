package deploy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/configedit"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

const newServiceBlock = `[services.worker]
way = "host"
repo = "acme/app"
build = ["true"]
artifacts = ["bin"]
run = ["./bin/worker"]

[services.worker.env]
MODE = "fast"
`

func proposeNew(t *testing.T, r *rig, id string) {
	t.Helper()
	propose(t, r, id, services.Edit{Service: "worker", Block: newServiceBlock, Reason: "a worker next to the app"})
}

// test:config-propose-service-applied-through-keeper (D-467): a proposed new
// service is shown to the owner as the full block, and after "apply" the file
// is the old text plus that block verbatim (old bytes in the backup), the
// keeper's next load sees the service, the running service is not restarted
// and the audit and the outcome say so.
func TestConfigProposeServiceAppliedThroughKeeper(t *testing.T) {
	t.Parallel()
	r, k, owner, s, path := editRig(t)
	pid0, _ := r.sup.Running(s.Name)
	proposeNew(t, r, "ce-n1")
	poll(t, k)
	asks := owner.asked()
	if len(asks) != 1 || asks[0].Validate() != nil {
		t.Fatalf("asks %+v", asks)
	}
	if text := asks[0].Text(); !strings.Contains(text, newServiceBlock) || !strings.Contains(text, "worker") || !strings.Contains(text, "a worker next to the app") {
		t.Fatalf("ask does not show the full block:\n%s", text)
	}
	if got := readFile(t, path); got != editServicesTOML {
		t.Fatalf("file changed before the owner answered:\n%s", got)
	}
	owner.set(func() { owner.answers["keeper-config-ce-n1"] = "apply" })
	poll(t, k)
	if got, want := readFile(t, path), strings.TrimRight(editServicesTOML, "\n")+"\n\n"+newServiceBlock; got != want {
		t.Fatalf("file after apply:\n%s\nwant:\n%s", got, want)
	}
	if got := readFile(t, filepath.Join(r.home, "keeper", "configedits", "backups", "ce-n1-services.toml")); got != editServicesTOML {
		t.Fatalf("backup:\n%s", got)
	}
	m, err := k.Services()
	if err != nil || m["worker"] == nil || m["worker"].Env["MODE"] != "fast" || m["svc"] == nil {
		t.Fatalf("services after apply: %v %v", m, err)
	}
	if pid, up := r.sup.Running(s.Name); !up || pid != pid0 {
		t.Fatalf("an existing service was restarted (up %v pid %d was %d)", up, pid, pid0)
	}
	if ph, out, _ := configedit.Outcome(r.home, "ce-n1"); ph != "done" || out != "applied" {
		t.Fatalf("state %q %q", ph, out)
	}
	var steps []string
	for _, a := range auditSteps(t, r.home) {
		steps = append(steps, a.Step)
		if a.Service != "worker" || !strings.Contains(a.Value, "[services.worker]") {
			t.Errorf("audit row: %+v", a)
		}
	}
	if strings.Join(steps, ",") != "proposed,approved,written,applied" {
		t.Fatalf("audit steps: %v", steps)
	}
	owner.set(func() {})
	if n := strings.Join(owner.notices, "\n"); !strings.Contains(n, "worker") || !strings.Contains(n, "foreman deploy worker") {
		t.Fatalf("owner notices: %q", owner.notices)
	}
}

// test:config-propose-service-refuses-stale-or-existing (D-467): a block whose
// name already exists is refused when the keeper opens it, and one whose name
// appeared after the owner was asked (hand edit) is refused at apply without
// touching the file.
func TestConfigProposeServiceRefusesStaleOrExisting(t *testing.T) {
	t.Parallel()
	r, k, owner, _, path := editRig(t)
	propose(t, r, "ce-n2", services.Edit{Service: "svc", Block: strings.ReplaceAll(newServiceBlock, "worker", "svc")})
	poll(t, k)
	if ph, out, _ := configedit.Outcome(r.home, "ce-n2"); ph != "done" || !strings.HasPrefix(out, "invalid") {
		t.Fatalf("existing name: %q %q", ph, out)
	}
	proposeNew(t, r, "ce-n3")
	poll(t, k)
	hand := editServicesTOML + "\n[services.worker]\nway = \"host\"\nrepo = \"acme/app\"\nbuild = [\"true\"]\nartifacts = [\"bin\"]\nrun = [\"./bin/other\"]\n"
	if err := os.WriteFile(path, []byte(hand), 0o600); err != nil {
		t.Fatal(err)
	}
	owner.set(func() { owner.answers["keeper-config-ce-n3"] = "apply" })
	poll(t, k)
	if got := readFile(t, path); got != hand {
		t.Fatalf("file changed on a stale proposal:\n%s", got)
	}
	if ph, out, _ := configedit.Outcome(r.home, "ce-n3"); ph != "done" || !strings.HasPrefix(out, "failed") {
		t.Fatalf("stale: %q %q", ph, out)
	}
}
