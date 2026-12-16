package configedit

import (
	"context"
	"maps"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/testkit"
)

// splitLab moves lab's env into its file and returns the editor with restarts
// counted (a restart settles unless ok is false).
func splitLab(t *testing.T, ok bool) (home, p string, o *owner, ed *Editor, restarts *[]string) {
	t.Helper()
	home, p, o, _, ed = moveSetup(t)
	if !openAndAnswer(t, ed, o, "ce-sp", moveEdit(services.MoveSplit), "apply") {
		t.Fatal("split not applied")
	}
	restarts = &[]string{}
	ed.RestartKeep = func(_ context.Context, s *services.Service) Result {
		*restarts = append(*restarts, "keep:"+s.Name)
		return Result{Service: s.Name, OK: ok, Detail: "unhealthy"}
	}
	ed.Restart = func(_ context.Context, s *services.Service) { *restarts = append(*restarts, "restart:"+s.Name) }
	return home, p, o, ed, restarts
}

// test:env-edit-targets-env-file (D-461): an env.X proposal on a service whose env
// lives in env_file edits that file (change or add), leaves services.toml
// untouched, backs the file up, changes the resolved Env in X only and restarts
// the service like an inline env edit.
func TestEnvEditTargetsEnvFile(t *testing.T) {
	t.Parallel()
	home, p, o, ed, restarts := splitLab(t, true)
	tomlBefore := testkit.ReadFile(t, p)
	envFile := filepath.Join(home, "config", "env", "lab.env")
	fileBefore := testkit.ReadFile(t, envFile)
	before := envOf(t, ed)["lab"]
	for i, e := range []services.Edit{
		{Service: "lab", Key: "env.NOTE", Value: "x=y # z", Reason: "r", Proposer: "w"},
		{Service: "lab", Key: "env.ADDED", Value: "1", Reason: "r", Proposer: "w"},
	} {
		id := []string{"ce-e1", "ce-e2"}[i]
		if !openAndAnswer(t, ed, o, id, e, "apply") {
			t.Fatalf("%s: not applied", id)
		}
		if got := testkit.ReadFile(t, p); got != tomlBefore {
			t.Fatalf("%s: services.toml changed:\n%s", id, got)
		}
		if ph, out, _ := Outcome(home, id); ph != "done" || out != "applied" {
			t.Fatalf("%s: state %q %q", id, ph, out)
		}
	}
	want := maps.Clone(before)
	want["NOTE"], want["ADDED"] = "x=y # z", "1"
	if got := envOf(t, ed)["lab"]; !maps.Equal(got, want) {
		t.Fatalf("env:\n%v\nwant\n%v", got, want)
	}
	if got := testkit.ReadFile(t, filepath.Join(home, "keeper", "configedits", "backups", "ce-e1-lab.env")); got != fileBefore {
		t.Fatalf("backup:\n%s", got)
	}
	if len(*restarts) != 2 || (*restarts)[0] != "keep:lab" {
		t.Fatalf("restarts: %v", *restarts)
	}
}

// test:env-edit-rolls-back-env-file (D-461): when the restart is unhealthy the env
// file, not services.toml, is restored and the service restarts on it.
func TestEnvEditRollsBackEnvFile(t *testing.T) {
	t.Parallel()
	home, p, o, ed, restarts := splitLab(t, false)
	tomlBefore := testkit.ReadFile(t, p)
	envFile := filepath.Join(home, "config", "env", "lab.env")
	fileBefore := testkit.ReadFile(t, envFile)
	e := services.Edit{Service: "lab", Key: "env.NOTE", Value: "bad", Reason: "r", Proposer: "w"}
	openAndAnswer(t, ed, o, "ce-e3", e, "apply")
	if got := testkit.ReadFile(t, envFile); got != fileBefore {
		t.Fatalf("env file not restored:\n%s", got)
	}
	if got := testkit.ReadFile(t, p); got != tomlBefore {
		t.Fatalf("services.toml changed:\n%s", got)
	}
	if _, out, _ := Outcome(home, "ce-e3"); out != "rolled-back" || len(*restarts) != 2 || (*restarts)[1] != "restart:lab" {
		t.Fatalf("outcome %q restarts %v", out, *restarts)
	}
}
