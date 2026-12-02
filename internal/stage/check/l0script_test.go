package check

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

func runScript(t *testing.T, script []byte) (string, int) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "l0.sh")
	if err := os.WriteFile(path, script, 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("/bin/sh", path).CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return string(out), code
}

// test:l0-script-runs-check-commands (D-221): the generated script runs the
// commands the check stage plans, in its order (configured commands, then the
// project-wide [[ci]] ones), keeps going after a failure so one run reports all
// of them, and exits 1 when any failed; {base_sha} is the merge base with the
// default branch ref.
func TestL0ScriptRunsCheckCommands(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@users.noreply.example", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("commit", "-q", "--allow-empty", "-m", "base")
	base := git("rev-parse", "HEAD")
	git("update-ref", "refs/foreman/default", base)
	git("commit", "-q", "--allow-empty", "-m", "work")

	wide := [][]string{{"sh", "-c", `echo wide "$1" it\'s; exit 4`, "x", "{base_sha}"}, {"sh", "-c", "echo wide-last"}}
	script, n, err := L0Script(context.Background(), ScriptRequest{
		Repo: repo, BaseRef: "refs/foreman/default",
		Commands: [][]string{{"sh", "-c", "echo first"}, {"sh", "-c", "echo second; exit 3"}},
		Override: map[string]model.ProfileOverride{model.ProjectWide: {L0: &wide}},
	})
	if err != nil || n != 4 {
		t.Fatalf("L0Script: n=%d err=%v", n, err)
	}
	out, code := runScript(t, script)
	if code != 1 {
		t.Errorf("exit = %d, want 1\n%s", code, out)
	}
	order := []string{"first", "second", "FAILED (exit 3)", "wide " + base + " it's", "FAILED (exit 4)", "wide-last", "L0: 2 command(s) failed"}
	at := 0
	for _, w := range order {
		i := strings.Index(out[at:], w)
		if i < 0 {
			t.Fatalf("%q missing or out of order after offset %d:\n%s", w, at, out)
		}
		at += i + len(w)
	}

	script, n, err = L0Script(context.Background(), ScriptRequest{Repo: repo, Commands: [][]string{{"true"}}})
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if out, code := runScript(t, script); code != 0 || !strings.Contains(out, "all commands passed") {
		t.Errorf("passing script: exit %d\n%s", code, out)
	}
}

// test:l0-script-without-commands-passes (D-221): a project with no L0
// commands gets a script that exits 0.
func TestL0ScriptWithoutCommandsPasses(t *testing.T) {
	script, n, err := L0Script(context.Background(), ScriptRequest{Repo: t.TempDir()})
	if err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if out, code := runScript(t, script); code != 0 {
		t.Errorf("exit %d\n%s", code, out)
	}
}
