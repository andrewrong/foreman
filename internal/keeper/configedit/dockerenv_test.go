package configedit

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/testkit"
)

const boxTOML = baseTOML + `
[services.box]
way = "docker"
repo = "acme/box"
deploy = "auto"
env = { MODE = "slow", GREETING = "hello" }
`

// recreated records what Editor asked the docker way to bring up again: the
// service and the env it was given at that moment. Calls past len(errs) succeed.
type recreated struct {
	names []string
	envs  []map[string]string
	errs  []error
}

func (r *recreated) Recreate(_ context.Context, s *services.Service) error {
	r.names = append(r.names, s.Name)
	r.envs = append(r.envs, maps.Clone(s.Env))
	if len(r.errs) >= len(r.names) {
		return r.errs[len(r.names)-1]
	}
	return nil
}

// dockerSetup is a home with the docker service above and an editor whose
// host restarts and docker recreations are recorded.
func dockerSetup(t *testing.T, errs ...error) (home, p string, o *owner, ed *Editor, rc *recreated, notices *[]string, hostRestarts *[]string) {
	t.Helper()
	home, p = newHome(t)
	testkit.WriteFile(t, p, boxTOML)
	notices, hostRestarts = &[]string{}, &[]string{}
	o = &owner{answers: map[string]string{}}
	ed = newEditor(home, p, o, notices)
	rc = &recreated{errs: errs}
	ed.Docker = rc
	ed.RestartKeep = func(_ context.Context, s *services.Service) Result {
		*hostRestarts = append(*hostRestarts, s.Name)
		return Result{Service: s.Name, OK: true}
	}
	ed.Restart = func(_ context.Context, s *services.Service) { *hostRestarts = append(*hostRestarts, s.Name) }
	return home, p, o, ed, rc, notices, hostRestarts
}

func boxEnvEdit(v string) services.Edit {
	return services.Edit{Service: "box", Key: "env.GREETING", Value: v, Reason: "r", Proposer: "w"}
}

// test:env-edit-recreates-docker-service (D-474): an env.X edit on a way =
// "docker" service (inline, then after env-split in its env file) is asked of
// the owner, written, and the compose project of that one service is brought up
// again with the new env; the host restart path is not used.
func TestEnvEditRecreatesDockerService(t *testing.T) {
	t.Parallel()
	home, p, o, ed, rc, _, host := dockerSetup(t)
	if !openAndAnswer(t, ed, o, "ce-d1", boxEnvEdit("hi"), "apply") {
		t.Fatalf("not applied: %+v", o.asks)
	}
	if len(o.asks) != 1 || o.asks[0].Subject != "box" {
		t.Fatalf("asks: %+v", o.asks)
	}
	want := map[string]string{"MODE": "slow", "GREETING": "hi"}
	if !strings.Contains(testkit.ReadFile(t, p), `GREETING = "hi"`) || len(rc.envs) != 1 || !maps.Equal(rc.envs[0], want) || rc.names[0] != "box" || len(*host) != 0 {
		t.Fatalf("recreations %v %v host %v\n%s", rc.names, rc.envs, *host, testkit.ReadFile(t, p))
	}
	if _, out, _ := Outcome(home, "ce-d1"); out != "applied" {
		t.Fatalf("outcome %q", out)
	}
	// The same edit against an env file changes that file, not services.toml.
	if !openAndAnswer(t, ed, o, "ce-d2", services.Edit{Service: "box", Move: services.MoveSplit, Reason: "r", Proposer: "w"}, "apply") {
		t.Fatal("split not applied")
	}
	tomlBefore := testkit.ReadFile(t, p)
	if !openAndAnswer(t, ed, o, "ce-d3", boxEnvEdit("yo"), "apply") {
		t.Fatal("env file edit not applied")
	}
	want["GREETING"] = "yo"
	if len(rc.envs) != 2 || !maps.Equal(rc.envs[1], want) || testkit.ReadFile(t, p) != tomlBefore ||
		!strings.Contains(testkit.ReadFile(t, filepath.Join(home, "config", "env", "box.env")), "GREETING=yo\n") {
		t.Fatalf("recreations %v\n%s", rc.envs, testkit.ReadFile(t, p))
	}
}

// test:env-edit-rolls-back-docker-service (D-474): when bringing the project up
// with the new env fails, the old text is restored, the project is brought up
// again with the old env and the owner is told; when that fails as well the
// owner is told so, and nothing is silently left on the new value.
func TestEnvEditRollsBackDockerService(t *testing.T) {
	t.Parallel()
	for name, errs := range map[string][]error{
		"rollback up":   {errors.New("up failed"), nil},
		"rollback fail": {errors.New("up failed"), errors.New("still failing")},
	} {
		home, p, o, ed, rc, notices, host := dockerSetup(t, errs...)
		before := testkit.ReadFile(t, p)
		openAndAnswer(t, ed, o, "ce-d4", boxEnvEdit("bad"), "apply")
		if got := testkit.ReadFile(t, p); got != before {
			t.Fatalf("%s: not restored:\n%s", name, got)
		}
		if len(rc.envs) != 2 || rc.envs[0]["GREETING"] != "bad" || rc.envs[1]["GREETING"] != "hello" || len(*host) != 0 {
			t.Fatalf("%s: recreations %v host %v", name, rc.envs, *host)
		}
		if _, out, _ := Outcome(home, "ce-d4"); out != "rolled-back" {
			t.Fatalf("%s: outcome %q", name, out)
		}
		all := strings.Join(*notices, "\n")
		if !strings.Contains(all, "up failed") || strings.Contains(all, "still failing") != (errs[1] != nil) {
			t.Fatalf("%s: notices:\n%s", name, all)
		}
	}
}

// test:env-split-accepts-docker-service (D-474): env-split and env-join on a
// docker service keep its resolved env and recreate nothing; a key other than
// env.X is still refused for it.
func TestEnvSplitAcceptsDockerService(t *testing.T) {
	t.Parallel()
	home, p, o, ed, rc, _, _ := dockerSetup(t)
	before := envOf(t, ed)
	for i, mv := range []string{services.MoveSplit, services.MoveJoin} {
		if !openAndAnswer(t, ed, o, "ce-m"+string(rune('1'+i)), services.Edit{Service: "box", Move: mv, Reason: "r", Proposer: "w"}, "apply") {
			t.Fatalf("%s not applied", mv)
		}
	}
	if after := envOf(t, ed); !maps.EqualFunc(before, after, maps.Equal[map[string]string]) || len(rc.names) != 0 {
		t.Fatalf("env %v recreated %v", after, rc.names)
	}
	joined := testkit.ReadFile(t, p)
	m, _ := ed.Services()
	ed.Open(context.Background(), "ce-m3", services.Edit{Service: "box", Key: "keep", Value: "3", Reason: "r", Proposer: "w"}, m)
	if _, out, _ := Outcome(home, "ce-m3"); !strings.HasPrefix(out, "invalid") || testkit.ReadFile(t, p) != joined {
		t.Fatalf("outcome %q", out)
	}
}
