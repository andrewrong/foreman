package configedit

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/testkit"
)

const envTOML = baseTOML + `
[services.lab]
way = "host"
repo = "acme/app"
build = ["true"]
artifacts = ["bin"]
run = ["./bin/lab"]
env = { CREW_SECRETS = "/srv/vault/dir", PI_LAB_ENV_FILE = "/srv/lab/.env", NOTE = "a=b, c # d", SP = "  pad  ", EMPTY = "" }  # lab env
keep = 5
`

func moveEdit(move string) services.Edit {
	return services.Edit{Service: "lab", Move: move, Reason: "env in its own file", Proposer: "req-window"}
}

// moveSetup is a home whose services.toml has the env above and an editor that
// fails the test on any restart.
func moveSetup(t *testing.T) (home, p string, o *owner, notices *[]string, ed *Editor) {
	t.Helper()
	home, p = newHome(t)
	testkit.WriteFile(t, p, envTOML)
	o, notices = &owner{answers: map[string]string{}}, &[]string{}
	ed = newEditor(home, p, o, notices)
	ed.Restart = func(context.Context, *services.Service) { t.Error("a service was restarted") }
	ed.RestartKeep = func(context.Context, *services.Service) Result { t.Error("a service was restarted"); return Result{} }
	return home, p, o, notices, ed
}

func envOf(t *testing.T, ed *Editor) map[string]map[string]string {
	t.Helper()
	m, err := ed.Services()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]string{}
	for n, s := range m {
		out[n] = maps.Clone(s.Env)
	}
	return out
}

func openAndAnswer(t *testing.T, ed *Editor, o *owner, id string, e services.Edit, answer string) bool {
	t.Helper()
	m, _ := ed.Services()
	ed.Open(context.Background(), id, e, m)
	ed.Process(context.Background(), nil)
	o.answers["keeper-config-"+id] = answer
	return ed.Process(context.Background(), nil)
}

// test:env-split-applied-through-keeper (D-461): the owner is shown the service,
// the count, the names and "全部一致" but no value; on "apply" the env file is
// written (0600), services.toml names it, the backup holds the old text, every
// service resolves to the same Env, and nothing is restarted.
func TestEnvSplitAppliedThroughKeeper(t *testing.T) {
	t.Parallel()
	home, p, o, notices, ed := moveSetup(t)
	before := envOf(t, ed)
	m, _ := ed.Services()
	ed.Open(context.Background(), "ce-s1", moveEdit(services.MoveSplit), m)
	ed.Process(context.Background(), nil)
	if len(o.asks) != 1 || o.asks[0].Validate() != nil {
		t.Fatalf("asks: %+v", o.asks)
	}
	q := o.asks[0].Text()
	for _, want := range []string{"lab", "5 个", "CREW_SECRETS", "PI_LAB_ENV_FILE", "NOTE", "全部一致"} {
		if !strings.Contains(q, want) {
			t.Errorf("question lacks %q:\n%s", want, q)
		}
	}
	for _, leak := range []string{"/srv/vault/dir", "/srv/lab/.env", "a=b", "pad"} {
		if strings.Contains(q, leak) {
			t.Errorf("question shows a value %q:\n%s", leak, q)
		}
	}
	if got := testkit.ReadFile(t, p); got != envTOML {
		t.Fatalf("file changed before the owner answered:\n%s", got)
	}
	o.answers["keeper-config-ce-s1"] = "apply"
	if !ed.Process(context.Background(), nil) {
		t.Fatal("services.toml did not change")
	}
	envFile := filepath.Join(home, "config", "env", "lab.env")
	if got := testkit.ReadFile(t, envFile); got != "CREW_SECRETS=/srv/vault/dir\nEMPTY=\nNOTE=a=b, c # d\nPI_LAB_ENV_FILE=/srv/lab/.env\nSP=  pad  \n" {
		t.Fatalf("env file:\n%s", got)
	}
	if fi, err := os.Stat(envFile); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("env file mode: %v %v", fi, err)
	}
	if got := testkit.ReadFile(t, p); !strings.Contains(got, `env_file = "env/lab.env"`) || strings.Contains(got, "CREW_SECRETS") || !strings.Contains(got, "keep = 5") {
		t.Fatalf("services.toml:\n%s", got)
	}
	if testkit.ReadFile(t, filepath.Join(home, "keeper", "configedits", "backups", "ce-s1-services.toml")) != envTOML {
		t.Fatal("backup is not the old text")
	}
	if after := envOf(t, ed); !maps.EqualFunc(before, after, maps.Equal[map[string]string]) {
		t.Fatalf("resolved env changed:\n%v\n%v", before, after)
	}
	if ph, out, _ := Outcome(home, "ce-s1"); ph != "done" || out != "applied" {
		t.Fatalf("state %q %q", ph, out)
	}
	log := testkit.ReadFile(t, filepath.Join(home, "keeper", "config-edits.jsonl"))
	if strings.Contains(log, "/srv/vault/dir") || !strings.Contains(log, `"applied"`) {
		t.Fatalf("audit:\n%s", log)
	}
	if n := strings.Join(*notices, "\n"); !strings.Contains(n, "未重启") {
		t.Fatalf("notices: %q", *notices)
	}
}

// test:env-join-reverses-split (D-461): the reverse move puts the env back in
// services.toml with the same resolved Env, keeps the env file in the backups,
// and restarts nothing; a split can follow again.
func TestEnvJoinReversesSplit(t *testing.T) {
	t.Parallel()
	home, p, o, _, ed := moveSetup(t)
	before := envOf(t, ed)
	if !openAndAnswer(t, ed, o, "ce-s1", moveEdit(services.MoveSplit), "apply") {
		t.Fatal("split not applied")
	}
	if !openAndAnswer(t, ed, o, "ce-j1", moveEdit(services.MoveJoin), "apply") {
		t.Fatal("join not applied")
	}
	if got := testkit.ReadFile(t, p); strings.Contains(got, "env_file") || !strings.Contains(got, "[services.lab.env]") {
		t.Fatalf("services.toml:\n%s", got)
	}
	if after := envOf(t, ed); !maps.EqualFunc(before, after, maps.Equal[map[string]string]) {
		t.Fatalf("resolved env changed:\n%v\n%v", before, after)
	}
	if _, err := os.Stat(filepath.Join(home, "config", "env", "lab.env")); err == nil {
		t.Fatal("the env file is still in place")
	}
	if !strings.Contains(testkit.ReadFile(t, filepath.Join(home, "keeper", "configedits", "backups", "ce-j1-lab.env")), "PI_LAB_ENV_FILE=/srv/lab/.env") {
		t.Fatal("the env file was not kept in the backups")
	}
	if !openAndAnswer(t, ed, o, "ce-s2", moveEdit(services.MoveSplit), "apply") {
		t.Fatal("second split not applied")
	}
}

// test:env-split-refuses-without-changes (D-461): a service without env, a value
// that cannot be carried, an existing target file and a file that changed after
// the owner was asked all end with the files untouched.
func TestEnvSplitRefusesWithoutChanges(t *testing.T) {
	t.Parallel()
	home, p, o, notices, ed := moveSetup(t)
	m, _ := ed.Services()
	ed.Open(context.Background(), "ce-x1", services.Edit{Service: "web", Move: services.MoveSplit, Reason: "r", Proposer: "w"}, m)
	if ph, out, _ := Outcome(home, "ce-x1"); ph != "done" || !strings.HasPrefix(out, "invalid") {
		t.Fatalf("service without env: %q %q", ph, out)
	}
	testkit.WriteFile(t, p, strings.Replace(envTOML, `EMPTY = "" }`, `NL = "a\nb" }`, 1))
	ed.Open(context.Background(), "ce-x2", moveEdit(services.MoveSplit), m)
	if _, out, _ := Outcome(home, "ce-x2"); !strings.HasPrefix(out, "invalid") {
		t.Fatalf("value with a newline: %q", out)
	}
	testkit.WriteFile(t, p, envTOML)
	envFile := filepath.Join(home, "config", "env", "lab.env")
	testkit.WriteFile(t, envFile, "OTHER=1\n")
	ed.Open(context.Background(), "ce-x3", moveEdit(services.MoveSplit), m)
	if _, out, _ := Outcome(home, "ce-x3"); !strings.HasPrefix(out, "invalid") {
		t.Fatalf("existing target file: %q", out)
	}
	if err := os.Remove(envFile); err != nil {
		t.Fatal(err)
	}
	ed.Open(context.Background(), "ce-x4", moveEdit(services.MoveSplit), m)
	ed.Process(context.Background(), nil)
	stale := strings.Replace(envTOML, "keep = 5", "keep = 5\nboot = true", 1)
	testkit.WriteFile(t, p, stale)
	testkit.WriteFile(t, envFile, "OTHER=1\n")
	o.answers["keeper-config-ce-x4"] = "apply"
	if ed.Process(context.Background(), nil) {
		t.Fatal("applied over a file that appeared")
	}
	if testkit.ReadFile(t, p) != stale || testkit.ReadFile(t, envFile) != "OTHER=1\n" {
		t.Fatal("files changed by a refused apply")
	}
	if _, out, _ := Outcome(home, "ce-x4"); !strings.HasPrefix(out, "failed") || len(*notices) == 0 {
		t.Fatalf("outcome %q, notices %q", out, *notices)
	}
}

// test:env-move-propose-validates (D-461): ProposeMove plans against the live
// file and returns an id; Validate refuses malformed moves.
func TestEnvMoveProposeValidates(t *testing.T) {
	t.Parallel()
	home, _, _, _, _ := moveSetup(t)
	id, err := ProposeMove(home, moveEdit(services.MoveSplit))
	if err != nil || !strings.HasPrefix(id, "ce-") {
		t.Fatalf("id %q err %v", id, err)
	}
	if _, err := ProposeMove(home, services.Edit{Service: "web", Move: services.MoveSplit, Reason: "r"}); err == nil {
		t.Fatal("a service without env was proposed")
	}
	if _, err := ProposeMove(home, moveEdit(services.MoveJoin)); err == nil {
		t.Fatal("join of a service without env_file was proposed")
	}
	if err := (services.Edit{Service: "lab", Move: "sideways", Reason: "r"}).Validate(); err == nil {
		t.Fatal("unknown move accepted")
	}
	if err := (services.Edit{Service: "lab", Move: services.MoveSplit, Key: "keep", Reason: "r"}).Validate(); err == nil {
		t.Fatal("a move with a key accepted")
	}
}
