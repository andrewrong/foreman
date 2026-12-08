package check

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// fakeLinter writes an executable named name that appends its arguments to a
// log and exits with code; it returns the program path and the log path.
func fakeLinter(t *testing.T, dir, name string, code int) (prog, log string) {
	t.Helper()
	prog, log = filepath.Join(dir, name), filepath.Join(dir, name+".args")
	body := "#!/bin/sh\necho \"$*\" >> '" + log + "'\nexit " + strconv.Itoa(code) + "\n"
	if err := os.WriteFile(prog, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return prog, log
}

func readLines(t *testing.T, p string) []string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// test:coder-l0-autofixes-before-lint (D-224 1): in the coder's L0 run the
// golangci-lint command is first run with --fix, then read-only; commands that
// are not golangci-lint are not touched.
func TestCoderL0AutofixesBeforeLint(t *testing.T) {
	repo, _ := scriptRepo(t, map[string]string{"a.txt": "a"}, map[string]string{"b.txt": "b"})
	bin := t.TempDir()
	lint, log := fakeLinter(t, bin, "golangci-lint", 0)
	other, otherLog := fakeLinter(t, bin, "other-tool", 0)
	out, code, _ := runScript(t, repo, ScriptRequest{Commands: [][]string{{other, "run"}, {lint, "run", "./..."}}})
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	lines := readLines(t, log)
	if len(lines) != 2 || !strings.Contains(lines[0], "--fix") || strings.Contains(lines[1], "--fix") {
		t.Fatalf("golangci-lint runs = %q, want a --fix run then a read-only one", lines)
	}
	if got := readLines(t, otherLog); len(got) != 1 || got[0] != "run" {
		t.Errorf("other tool runs = %q, want one untouched", got)
	}
}

// test:check-stage-lint-read-only-concise (D-224 1, 4): the check stage runs
// golangci-lint once, never with --fix, with the concise output flags.
func TestCheckStageLintReadOnlyConcise(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": sumTest})
	lint, log := fakeLinter(t, w.root, "golangci-lint", 0)
	r := w.req()
	r.Commands = [][]string{{lint, "run", "./..."}}
	if ev, err := Run(context.Background(), w.env, r); err != nil || ev.Name != "check_pass" {
		t.Fatalf("event %+v err %v", ev, err)
	}
	lines := readLines(t, log)
	if len(lines) != 1 || strings.Contains(lines[0], "--fix") ||
		!strings.Contains(lines[0], "--allow-serial-runners") || !strings.Contains(lines[0], "--output.text.print-issued-lines=false") || !strings.Contains(lines[0], "--output.text.colors=false") {
		t.Errorf("golangci-lint runs = %q, want one read-only concise run", lines)
	}
}

// test:l0-concise-argv (D-224 4): the tools' own flags are added after the
// subcommand, behind launchers too, and never twice or over the project's own.
func TestL0ConciseArgv(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"golangci", []string{"golangci-lint", "run", "./..."},
			[]string{"golangci-lint", "run", "--allow-serial-runners", "--output.text.print-issued-lines=false", "--output.text.colors=false", "./..."}},
		{"launcher", []string{"go", "tool", "golangci-lint", "run"},
			[]string{"go", "tool", "golangci-lint", "run", "--allow-serial-runners", "--output.text.print-issued-lines=false", "--output.text.colors=false"}},
		{"own colors", []string{"golangci-lint", "run", "--output.text.colors=true"},
			[]string{"golangci-lint", "run", "--allow-serial-runners", "--output.text.print-issued-lines=false", "--output.text.colors=true"}},
		{"arch", []string{"go-arch-lint", "check"}, []string{"go-arch-lint", "check", "--output-color=false"}},
		{"not a lint run", []string{"golangci-lint", "version"}, []string{"golangci-lint", "version"}},
		{"other", []string{"go", "vet", "./..."}, []string{"go", "vet", "./..."}},
	}
	for _, c := range cases {
		got := conciseArgv(c.in)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if again := conciseArgv(got); !slices.Equal(again, got) {
			t.Errorf("%s: not idempotent: %q", c.name, again)
		}
	}
}

// test:l0-waiver-must-name-failing-command (D-224 3): with a failed L0 run on
// record, a waiver is accepted only when its reason names a failing command.
func TestL0WaiverMustNameFailingCommand(t *testing.T) {
	repo, _ := scriptRepo(t, map[string]string{"a.txt": "a"}, map[string]string{"b.txt": "b"})
	lint, _ := fakeLinter(t, t.TempDir(), "golangci-lint", 1)
	_, code, runDir := runScript(t, repo, ScriptRequest{Commands: [][]string{{lint, "run"}}})
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	ctx := context.Background()
	if p, _ := L0Gate(ctx, runDir, ""); p == "" {
		t.Error("no waiver and a failed run: want a problem")
	}
	if p, _ := L0Gate(ctx, runDir, "environment is flaky"); !strings.Contains(p, "golangci-lint") {
		t.Errorf("a waiver naming no command: problem %q, want one naming golangci-lint", p)
	}
	if p, _ := L0Gate(ctx, runDir, "golangci-lint cannot load the config in the sandbox"); p != "" {
		t.Errorf("a waiver naming the failing command: problem %q, want none", p)
	}
}
