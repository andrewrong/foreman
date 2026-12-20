package rehearse

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type call struct {
	dir  string
	argv []string
}

// fakeAcc records every command and answers exit codes by the last argv word
// group (the shell line, or the install command).
func fakeAcc(t *testing.T, dir string, exits map[string]int) (Acc, *[]call) {
	t.Helper()
	var calls []call
	return Acc{
		Environ:  func() []string { return []string{"PATH=/usr/bin:/bin", "GOROOT=/keeper/go"} },
		LookMise: func() (string, error) { return "/opt/mise/bin/mise", nil },
		Checkout: func(context.Context, []string, string) (string, func(), error) { return dir, func() {}, nil },
		Exec: func(_ context.Context, d string, _, argv []string) (string, int, error) {
			calls = append(calls, call{d, argv})
			return "boom", exits[strings.Join(argv[3:], " ")], nil
		},
	}, &calls
}

func bunRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"mise.toml": "[tools]\nnode = \"24\"\nbun = \"1.4.2\"\n", "pwa/package.json": "{}\n", "pwa/tsconfig.json": "{}\n", "pwa/bun.lock": "{}\n",
	} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// test:rehearsal-prepare-steps-real (D-425 1): stage 1 runs the install plan
// of internal/stage/check (the plan draft check uses, D-424) in the checkout
// before the L0 commands; a failing install fails the stage and names it.
func TestRehearsalPrepareStepsReal(t *testing.T) {
	dir := bunRepo(t)
	acc, calls := fakeAcc(t, dir, nil)
	rep := Run(context.Background(), Inputs{Project: "p", Sources: []string{"x"}, Branch: "main", Acc: acc, L0: []string{"cd pwa && bun test"}})
	if len(*calls) < 2 {
		t.Fatalf("want the install and then the L0 command: %+v", *calls)
	}
	first := (*calls)[0]
	if got := strings.Join(first.argv[len(first.argv)-4:], " "); got != "bun install --frozen-lockfile --backend=copyfile" || first.dir != filepath.Join(dir, "pwa") || first.argv[1] != "exec" {
		t.Errorf("first command %+v, want the root's install through mise", first)
	}
	if last := (*calls)[1]; last.argv[len(last.argv)-1] != "cd pwa && bun test" {
		t.Errorf("L0 command must follow the install: %+v", *calls)
	}
	prep := stepOf(rep, StagePrepare)
	if prep == nil || !prep.OK {
		t.Fatalf("prepare stage %+v", prep)
	}

	acc, _ = fakeAcc(t, dir, map[string]int{"bun install --frozen-lockfile --backend=copyfile": 1})
	rep = Run(context.Background(), Inputs{Project: "p", Sources: []string{"x"}, Branch: "main", Acc: acc, L0: []string{"true"}})
	prep = stepOf(rep, StagePrepare)
	if prep == nil || prep.OK || !strings.Contains(prep.Detail, "bun install") || prep.Class != ClassProject {
		t.Errorf("failed install must fail the prepare stage naming it: %+v", prep)
	}
}

func stepOf(r Report, stage string) *Step {
	for i := range r.Steps {
		if r.Steps[i].Stage == stage && !r.Steps[i].OK {
			return &r.Steps[i]
		}
	}
	for i := range r.Steps {
		if r.Steps[i].Stage == stage {
			return &r.Steps[i]
		}
	}
	return nil
}
