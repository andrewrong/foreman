package configedit

import (
	"context"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/testkit"
)

const ollamaTOML = baseTOML + `
[services.ollama]
way = "external"
run = ["/opt/ollama/bin/ollama", "serve"]
health = "http://127.0.0.1:11434/api/version"
boot = true
env = { OLLAMA_HOST = "127.0.0.1:11434", OLLAMA_KEEP_ALIVE = "  5m  " }
`

func ollamaEdit(move string) services.Edit {
	return services.Edit{Service: "ollama", Move: move, Reason: "env in its own file", Proposer: "req-window"}
}

// externalSetup is a home with the external service above and an editor whose
// restarts are recorded (a restart settles unless ok is false).
func externalSetup(t *testing.T, ok bool) (home, p string, o *owner, ed *Editor, restarts *[]string) {
	t.Helper()
	home, p = newHome(t)
	testkit.WriteFile(t, p, ollamaTOML)
	var notices []string
	o = &owner{answers: map[string]string{}}
	ed = newEditor(home, p, o, &notices)
	restarts = &[]string{}
	ed.RestartKeep = func(_ context.Context, s *services.Service) Result {
		*restarts = append(*restarts, "keep:"+s.Name)
		return Result{Service: s.Name, OK: ok, Detail: "unhealthy"}
	}
	ed.Restart = func(_ context.Context, s *services.Service) { *restarts = append(*restarts, "restart:"+s.Name) }
	return home, p, o, ed, restarts
}

// test:env-split-accepts-external-service (D-471): env-split on a way = "external"
// service is planned and applied like a host's: the env file holds the variables
// verbatim, services.toml names it, the resolved Env is identical and nothing
// is restarted.
func TestEnvSplitAcceptsExternalService(t *testing.T) {
	t.Parallel()
	home, p, o, ed, restarts := externalSetup(t, true)
	before := envOf(t, ed)
	if !openAndAnswer(t, ed, o, "ce-o1", ollamaEdit(services.MoveSplit), "apply") {
		t.Fatalf("not applied: %+v", o.asks)
	}
	if got := testkit.ReadFile(t, filepath.Join(home, "config", "env", "ollama.env")); got != "OLLAMA_HOST=127.0.0.1:11434\nOLLAMA_KEEP_ALIVE=  5m  \n" {
		t.Fatalf("env file:\n%s", got)
	}
	if got := testkit.ReadFile(t, p); !strings.Contains(got, `env_file = "env/ollama.env"`) || strings.Contains(got, "OLLAMA_HOST") || !strings.Contains(got, `way = "external"`) {
		t.Fatalf("services.toml:\n%s", got)
	}
	if after := envOf(t, ed); !maps.EqualFunc(before, after, maps.Equal[map[string]string]) {
		t.Fatalf("resolved env changed:\n%v\n%v", before, after)
	}
	if len(*restarts) != 0 {
		t.Fatalf("restarted: %v", *restarts)
	}
	if !openAndAnswer(t, ed, o, "ce-o2", ollamaEdit(services.MoveJoin), "apply") {
		t.Fatal("join not applied")
	}
	if after := envOf(t, ed); !maps.EqualFunc(before, after, maps.Equal[map[string]string]) || strings.Contains(testkit.ReadFile(t, p), "env_file") {
		t.Fatalf("join: env %v\n%s", after, testkit.ReadFile(t, p))
	}
}

// test:env-edit-restarts-external-service (D-471): an env.X edit on an external
// service (inline, then in its env file) changes only that variable, restarts
// it and, when it is unhealthy afterwards, restores the file and restarts again.
func TestEnvEditRestartsExternalService(t *testing.T) {
	t.Parallel()
	home, p, o, ed, restarts := externalSetup(t, true)
	before := envOf(t, ed)["ollama"]
	edit := func(v string) services.Edit {
		return services.Edit{Service: "ollama", Key: "env.OLLAMA_KEEP_ALIVE", Value: v, Reason: "r", Proposer: "w"}
	}
	if !openAndAnswer(t, ed, o, "ce-o3", edit("10m"), "apply") {
		t.Fatal("inline edit not applied")
	}
	want := maps.Clone(before)
	want["OLLAMA_KEEP_ALIVE"] = "10m"
	if got := envOf(t, ed)["ollama"]; !maps.Equal(got, want) || len(*restarts) != 1 || (*restarts)[0] != "keep:ollama" {
		t.Fatalf("env %v restarts %v", got, *restarts)
	}
	if !openAndAnswer(t, ed, o, "ce-o4", ollamaEdit(services.MoveSplit), "apply") {
		t.Fatal("split not applied")
	}
	envFile := filepath.Join(home, "config", "env", "ollama.env")
	fileBefore, tomlBefore := testkit.ReadFile(t, envFile), testkit.ReadFile(t, p)
	ed.RestartKeep = func(_ context.Context, s *services.Service) Result {
		*restarts = append(*restarts, "keep:"+s.Name)
		return Result{Service: s.Name, Detail: "unhealthy"}
	}
	openAndAnswer(t, ed, o, "ce-o5", edit("bad"), "apply")
	if got := testkit.ReadFile(t, envFile); got != fileBefore || testkit.ReadFile(t, p) != tomlBefore {
		t.Fatalf("not rolled back:\n%s", got)
	}
	if _, out, _ := Outcome(home, "ce-o5"); out != "rolled-back" || len(*restarts) != 3 || (*restarts)[2] != "restart:ollama" {
		t.Fatalf("outcome %q restarts %v", out, *restarts)
	}
}

// test:config-propose-still-refuses-docker-and-install (D-471): docker and
// install services take no env proposal and no move; an external service still
// refuses a key outside what it allows (keep), changing nothing.
func TestConfigProposeStillRefusesDockerAndInstall(t *testing.T) {
	t.Parallel()
	home, p, o, ed, restarts := externalSetup(t, true)
	text := ollamaTOML + "\n" + installBlock + `
[services.box]
way = "docker"
repo = "acme/box"
deploy = "auto"
`
	testkit.WriteFile(t, p, text)
	m, _ := ed.Services()
	for i, e := range []services.Edit{
		{Service: "tool", Key: "env.X", Value: "1", Reason: "r", Proposer: "w"},
		{Service: "box", Key: "env.X", Value: "1", Reason: "r", Proposer: "w"},
		{Service: "tool", Move: services.MoveSplit, Reason: "r", Proposer: "w"},
		{Service: "box", Move: services.MoveSplit, Reason: "r", Proposer: "w"},
		{Service: "ollama", Key: "keep", Value: "3", Reason: "r", Proposer: "w"},
	} {
		id := "ce-r" + string(rune('0'+i))
		ed.Open(context.Background(), id, e, m)
		if ph, out, _ := Outcome(home, id); ph != "done" || !strings.HasPrefix(out, "invalid") {
			t.Errorf("%s %s %s: state %q %q", id, e.Service, e.Key+e.Move, ph, out)
		}
	}
	if len(o.asks) != 0 || len(*restarts) != 0 || testkit.ReadFile(t, p) != text {
		t.Fatalf("asks %d restarts %v", len(o.asks), *restarts)
	}
}
