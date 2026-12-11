package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/configedit"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

const editServicesTOML = `# declared services
[services.svc]
way = "host"
repo = "acme/app"
build = ["sh", "-c", "mkdir -p bin && cp app.sh bin/app && cp mode bin/mode && chmod +x bin/app"]
artifacts = ["bin"]
run = ["./bin/app"]
deploy = "auto"
settle_wait = "20s"
settle_every = "5s"
settle_ok = 2

[services.svc.env]
GREETING = "hello" # kept
`

// editRig is a keeper whose services come from the real config/services.toml
// of its home, with one service deployed and healthy. The health probe says
// unhealthy while the file sets MODE = "bad".
func editRig(t *testing.T) (*rig, *Keeper, *fakeOwner, *services.Service, string) {
	return editRigWith(t, editServicesTOML)
}

func editRigWith(t *testing.T, toml string) (*rig, *Keeper, *fakeOwner, *services.Service, string) {
	t.Helper()
	r := newRig(t)
	path := filepath.Join(r.home, "config", "services.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	load := func() (map[string]*services.Service, error) { return services.Load(r.home, path) }
	m, err := load()
	if err != nil {
		t.Fatal(err)
	}
	s := m["svc"]
	r.commit("ok")
	r.dep.Probes["svc"] = func(context.Context) bool {
		b, _ := os.ReadFile(path)
		mode, _ := os.ReadFile(filepath.Join(s.Dir, "current", "bin", "mode"))
		return strings.TrimSpace(string(mode)) == "ok" && !strings.Contains(string(b), `MODE = "bad"`)
	}
	r.t.Cleanup(func() { r.sup.Stop("svc", 0) })
	r.dep.Wait = func(_ context.Context, d time.Duration) error { r.clk.Advance(d); return nil }
	k, owner := newKeeper(r, s)
	k.Services = load
	if res := one(t, r.deploy(context.Background(), []*services.Service{s}, "", true)); res.Result != ResultOK {
		t.Fatalf("first deploy: %+v", res)
	}
	return r, k, owner, s, path
}

func poll(t *testing.T, k *Keeper) {
	t.Helper()
	if err := k.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func propose(t *testing.T, r *rig, id string, e services.Edit) {
	t.Helper()
	if e.Service == "" {
		e.Service = "svc"
	}
	if e.Proposer == "" {
		e.Proposer = "requirement-window"
	}
	if e.Reason == "" {
		e.Reason = "the service needs more time to settle"
	}
	if err := Enqueue(r.home, Request{ID: id, Edit: &e}); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func auditSteps(t *testing.T, home string) []configedit.Audit {
	t.Helper()
	var out []configedit.Audit
	for _, l := range strings.Split(strings.TrimSpace(readFile(t, filepath.Join(home, "keeper", "config-edits.jsonl"))), "\n") {
		var a configedit.Audit
		if err := json.Unmarshal([]byte(l), &a); err != nil {
			t.Fatalf("audit line %q: %v", l, err)
		}
		out = append(out, a)
	}
	return out
}

// test:config-edit-asks-owner-first (D-377): a proposal is validated and then
// becomes an ask with the service, key, value, reason and proposer in it; the
// file and the process stay untouched until the owner answers, and asking is
// idempotent.
func TestConfigEditAsksOwnerFirst(t *testing.T) {
	t.Parallel()
	r, k, owner, s, path := editRig(t)
	pid0, _ := r.sup.Running(s.Name)
	propose(t, r, "ce-1", services.Edit{Key: "settle_wait", Value: "45s"})
	poll(t, k)
	poll(t, k)
	asks := owner.asked()
	if len(asks) != 1 {
		t.Fatalf("asks = %d, want 1", len(asks))
	}
	a := asks[0]
	if err := a.Validate(); err != nil {
		t.Fatalf("ask invalid: %v", err)
	}
	text := a.Text()
	for _, want := range []string{"svc", "settle_wait", "45s", "the service needs more time to settle", "requirement-window"} {
		if !strings.Contains(text, want) {
			t.Errorf("ask lacks %q:\n%s", want, text)
		}
	}
	if a.Recommended != "reject" || len(a.Options) != 2 || a.Options[0].ID != "apply" {
		t.Fatalf("options: %+v recommended %q", a.Options, a.Recommended)
	}
	if got := readFile(t, path); got != editServicesTOML {
		t.Fatalf("file changed before the owner answered:\n%s", got)
	}
	if pid, _ := r.sup.Running(s.Name); pid != pid0 {
		t.Fatal("service restarted before the owner answered")
	}
	if ph, _, ok := configedit.Outcome(r.home, "ce-1"); !ok || ph != "asking" {
		t.Fatalf("state: %q %v", ph, ok)
	}
}

// test:config-edit-apply-restarts-and-audits (D-377): after "apply" the file
// holds the new value (comments kept), the old bytes are in the backup, the
// service was restarted on the same release and settled, and every step is in
// the audit with proposer and approver.
func TestConfigEditApplyRestartsAndAudits(t *testing.T) {
	t.Parallel()
	r, k, owner, s, path := editRig(t)
	pid0, _ := r.sup.Running(s.Name)
	cur := CurrentSHA(s)
	propose(t, r, "ce-2", services.Edit{Key: "env.GREETING", Value: "hi"})
	poll(t, k)
	owner.set(func() { owner.answers["keeper-config-ce-2"] = "apply" })
	poll(t, k)
	want := strings.Replace(editServicesTOML, `GREETING = "hello" # kept`, `GREETING = "hi" # kept`, 1)
	if got := readFile(t, path); got != want {
		t.Fatalf("file after apply:\n%s\nwant:\n%s", got, want)
	}
	if got := readFile(t, filepath.Join(r.home, "keeper", "configedits", "backups", "ce-2-services.toml")); got != editServicesTOML {
		t.Fatalf("backup:\n%s", got)
	}
	if pid, up := r.sup.Running(s.Name); !up || pid == pid0 {
		t.Fatalf("service not restarted (up %v pid %d was %d)", up, pid, pid0)
	}
	if CurrentSHA(s) != cur {
		t.Fatal("a config change must not move the release")
	}
	recs := Records(s)
	if last := recs[len(recs)-1]; last.Result != ResultOK {
		t.Fatalf("deploy.jsonl: %+v", last)
	}
	if ph, out, _ := configedit.Outcome(r.home, "ce-2"); ph != "done" || out != "applied" {
		t.Fatalf("state %q %q", ph, out)
	}
	var steps []string
	for _, a := range auditSteps(t, r.home) {
		steps = append(steps, a.Step)
		if a.ID != "ce-2" || a.Proposer != "requirement-window" || a.Key != "env.GREETING" {
			t.Errorf("audit row: %+v", a)
		}
		if a.Step != "proposed" && a.Approver != "owner" {
			t.Errorf("audit step %s has no approver: %+v", a.Step, a)
		}
	}
	if strings.Join(steps, ",") != "proposed,approved,written,applied" {
		t.Fatalf("audit steps: %v", steps)
	}
	owner.set(func() {})
	if !strings.Contains(strings.Join(owner.notices, "\n"), "env.GREETING") {
		t.Fatalf("owner notices: %q", owner.notices)
	}
	poll(t, k)
	if len(owner.asked()) != 1 {
		t.Fatal("a finished proposal was asked again")
	}
}

// test:config-edit-rolls-back-unhealthy (D-377): a change that leaves the
// service unhealthy is undone: the old bytes come back, the service is
// restarted on them, the release does not move and the owner is told.
func TestConfigEditRollsBackUnhealthy(t *testing.T) {
	t.Parallel()
	r, k, owner, s, path := editRig(t)
	cur := CurrentSHA(s)
	propose(t, r, "ce-3", services.Edit{Key: "env.MODE", Value: "bad"})
	poll(t, k)
	owner.set(func() { owner.answers["keeper-config-ce-3"] = "apply" })
	poll(t, k)
	if got := readFile(t, path); got != editServicesTOML {
		t.Fatalf("file not restored:\n%s", got)
	}
	if pid, up := r.sup.Running(s.Name); !up || pid == 0 {
		t.Fatal("service not running after the rollback")
	}
	if CurrentSHA(s) != cur || readTrim(filepath.Join(s.Dir, "current", "bin", "mode")) != "ok" {
		t.Fatal("the release moved")
	}
	if !r.dep.healthy(context.Background(), s) {
		t.Fatal("service unhealthy after the rollback")
	}
	if ph, out, _ := configedit.Outcome(r.home, "ce-3"); ph != "done" || out != "rolled-back" {
		t.Fatalf("state %q %q", ph, out)
	}
	owner.set(func() {})
	if n := strings.Join(owner.notices, "\n"); !strings.Contains(n, "已恢复") {
		t.Fatalf("owner notices: %q", n)
	}
	steps := auditSteps(t, r.home)
	if last := steps[len(steps)-1]; last.Step != "rolled-back" || last.Approver != "owner" {
		t.Fatalf("audit: %+v", steps)
	}
}

// test:config-edit-reject-or-expire-changes-nothing (D-377): "reject", or no
// answer within configedit.TTL, leaves file and process alone and the outcome tells
// the proposer.
func TestConfigEditRejectOrExpireChangesNothing(t *testing.T) {
	t.Parallel()
	r, k, owner, s, path := editRig(t)
	pid0, _ := r.sup.Running(s.Name)
	propose(t, r, "ce-4", services.Edit{Key: "keep", Value: "9"})
	propose(t, r, "ce-5", services.Edit{Key: "keep", Value: "8"})
	poll(t, k)
	owner.set(func() { owner.answers["keeper-config-ce-4"] = "reject" })
	poll(t, k)
	if ph, out, _ := configedit.Outcome(r.home, "ce-4"); ph != "done" || out != "rejected" {
		t.Fatalf("ce-4: %q %q", ph, out)
	}
	if ph, _, _ := configedit.Outcome(r.home, "ce-5"); ph != "asking" {
		t.Fatalf("ce-5 phase %q", ph)
	}
	r.clk.Advance(configedit.TTL + time.Minute)
	poll(t, k)
	if ph, out, _ := configedit.Outcome(r.home, "ce-5"); ph != "done" || out != "expired" {
		t.Fatalf("ce-5: %q %q", ph, out)
	}
	if got := readFile(t, path); got != editServicesTOML {
		t.Fatalf("file changed:\n%s", got)
	}
	if pid, _ := r.sup.Running(s.Name); pid != pid0 {
		t.Fatal("service restarted")
	}
	// a late tap on the expired ask does nothing
	owner.set(func() { owner.answers["keeper-config-ce-5"] = "apply" })
	poll(t, k)
	if got := readFile(t, path); got != editServicesTOML {
		t.Fatal("an expired proposal was applied")
	}
	n := strings.Join(owner.notices, "\n")
	if !strings.Contains(n, "ce-4") || !strings.Contains(n, "ce-5") {
		t.Fatalf("owner notices: %q", n)
	}
}

// test:config-edit-refuses-invalid (D-377): a proposal that is not allowed, or
// whose candidate file `config check` rejects, never reaches the owner and the
// proposer reads why.
func TestConfigEditRefusesInvalid(t *testing.T) {
	t.Parallel()
	r, k, owner, _, path := editRig(t)
	k.CheckServices = func(_ context.Context, cand []byte) error {
		if strings.Contains(string(cand), `keep = 42`) {
			return errors.New("config check: keep 42 is not accepted")
		}
		return nil
	}
	propose(t, r, "ce-6", services.Edit{Key: "env.API_TOKEN", Value: "x"})
	propose(t, r, "ce-7", services.Edit{Key: "run", Value: "evil"})
	propose(t, r, "ce-8", services.Edit{Service: "ghost", Key: "keep", Value: "1"})
	propose(t, r, "ce-9", services.Edit{Key: "keep", Value: "42"})
	propose(t, r, "ce-10", services.Edit{Key: "health", Value: "http://example.com/h"})
	poll(t, k)
	if len(owner.asked()) != 0 {
		t.Fatalf("invalid proposals were asked: %+v", owner.asked())
	}
	for id, why := range map[string]string{"ce-6": "密钥", "ce-7": "范围", "ce-8": "ghost", "ce-9": "not accepted", "ce-10": "127.0.0.1"} {
		ph, out, ok := configedit.Outcome(r.home, id)
		if !ok || ph != "done" || !strings.HasPrefix(out, "invalid") || !strings.Contains(out, why) {
			t.Errorf("%s: %q %q %v, want invalid containing %q", id, ph, out, ok, why)
		}
	}
	if got := readFile(t, path); got != editServicesTOML {
		t.Fatal("file changed")
	}
}

// test:config-edit-waits-for-drain (D-377): a busy service is not restarted
// until it reports ready; the proposal stays "applying" across polls and is
// judged when the restart is done.
func TestConfigEditWaitsForDrain(t *testing.T) {
	t.Parallel()
	svc := newFakeSvc(t)
	toml := strings.Replace(editServicesTOML, `deploy = "auto"`, `deploy = "auto"
lifecycle = "http://`+svc.addr()+`/lifecycle"`, 1)
	svc.set(func(f *fakeSvc) { f.ready = true }) // nothing runs yet: the first deploy does not wait
	r, k, owner, s, path := editRigWith(t, toml)
	svc.set(func(f *fakeSvc) { f.ready = false })
	pid0, _ := r.sup.Running(s.Name)
	propose(t, r, "ce-11", services.Edit{Key: "env.GREETING", Value: "hi"})
	poll(t, k)
	owner.set(func() { owner.answers["keeper-config-ce-11"] = "apply" })
	poll(t, k)
	if !strings.Contains(readFile(t, path), `GREETING = "hi"`) {
		t.Fatal("file not written")
	}
	if ph, _, _ := configedit.Outcome(r.home, "ce-11"); ph != "applying" {
		t.Fatalf("phase %q, want applying while the service drains", ph)
	}
	if pid, _ := r.sup.Running(s.Name); pid != pid0 {
		t.Fatal("service replaced before it was ready")
	}
	svc.set(func(f *fakeSvc) { f.ready = true })
	poll(t, k)
	if ph, out, _ := configedit.Outcome(r.home, "ce-11"); ph != "done" || out != "applied" {
		t.Fatalf("state %q %q", ph, out)
	}
	if pid, up := r.sup.Running(s.Name); !up || pid == pid0 {
		t.Fatal("service not restarted once ready")
	}
}
