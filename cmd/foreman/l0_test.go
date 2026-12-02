package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// l0Session builds a session repository (default branch ref plus one commit of
// work) and a run directory holding the L0 script plan for cmds.
func l0Session(t *testing.T, cmds [][]string) (repo, runDir string) {
	t.Helper()
	repo, runDir = t.TempDir(), t.TempDir()
	git := func(args ...string) {
		t.Helper()
		full := append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@users.noreply.example", "-c", "commit.gpgsign=false"}, args...)
		if out, err := exec.Command("git", full...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("commit", "-q", "--allow-empty", "-m", "base")
	git("update-ref", "refs/foreman/default", "HEAD")
	if err := os.WriteFile(filepath.Join(repo, "work.txt"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-q", "-m", "work")
	req := stagecheck.ScriptRequest{Repo: repo, RunDir: runDir, BaseRef: "refs/foreman/default", Commands: cmds}
	if _, err := stagecheck.WriteScript(req, "/unused/foreman"); err != nil {
		t.Fatal(err)
	}
	return repo, runDir
}

func checkResult(t *testing.T, runDir, body string) (int, string) {
	t.Helper()
	p := filepath.Join(runDir, "result.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	return run([]string{"result", "check", p}, &out, &errb), errb.String()
}

// test:result-check-requires-l0 (D-222): a coder result with status ok is
// rejected by "foreman result check" unless the L0 script (foreman l0 run) has
// passed on the current code or the result carries an l0_waiver; a result that
// is not ok is not held to it, and a later edit invalidates an earlier pass.
func TestResultCheckRequiresL0(t *testing.T) {
	repo, runDir := l0Session(t, [][]string{{"sh", "-c", "test ! -e fail.flag"}})
	plan := filepath.Join(runDir, stagecheck.L0PlanFile)
	l0 := func() int {
		var out, errb bytes.Buffer
		return run([]string{"l0", "run", plan}, &out, &errb)
	}
	ok := strings.Replace(validResult, `"discoveries":[{"kind":"answer","text":"x","evidence":{"file":"nope"}}]`, `"notes":"n"`, 1)
	waived := strings.Replace(ok, `"notes":"n"`, `"notes":"n","l0_waiver":"pnpm install fails with EPERM in the sandbox"`, 1)

	if code, msg := checkResult(t, runDir, ok); code != 1 || !strings.Contains(msg, "L0 checks have not passed") || !strings.Contains(msg, "has not been run") {
		t.Fatalf("never run: exit %d, %q", code, msg)
	}
	if code, msg := checkResult(t, runDir, waived); code != 0 {
		t.Errorf("waived result rejected: exit %d, %q", code, msg)
	}
	blocked := strings.Replace(ok, `"status":"ok"`, `"status":"blocked"`, 1)
	if code, msg := checkResult(t, runDir, blocked); strings.Contains(msg, "L0 checks") {
		t.Errorf("a blocked result is held to L0 (exit %d): %q", code, msg)
	}

	if err := os.WriteFile(filepath.Join(repo, "fail.flag"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code := l0(); code != 1 {
		t.Fatalf("failing script exit %d", code)
	}
	if code, msg := checkResult(t, runDir, ok); code != 1 || !strings.Contains(msg, "last run failed") {
		t.Errorf("after a failing run: exit %d, %q", code, msg)
	}

	if err := os.Remove(filepath.Join(repo, "fail.flag")); err != nil {
		t.Fatal(err)
	}
	if code := l0(); code != 0 {
		t.Fatalf("passing script exit %d", code)
	}
	if code, msg := checkResult(t, runDir, ok); code != 0 {
		t.Errorf("after a passing run: exit %d, %q", code, msg)
	}

	if err := os.WriteFile(filepath.Join(repo, "work.txt"), []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, msg := checkResult(t, runDir, ok); code != 1 || !strings.Contains(msg, "changed after") {
		t.Errorf("after an edit: exit %d, %q", code, msg)
	}
}

// test:l0-subcommand-usage (D-222): foreman l0 without "run <plan>" is a usage
// error, and an unreadable plan is reported, not a panic.
func TestL0SubcommandUsage(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"l0"}, &out, &errb); code != 2 {
		t.Errorf("no args: exit %d", code)
	}
	out.Reset()
	if code := run([]string{"l0", "run", filepath.Join(t.TempDir(), "none.json")}, &out, &errb); code != 2 || !strings.Contains(out.String()+errb.String(), "cannot read the plan") {
		t.Errorf("missing plan: exit %d, %q %q", code, out.String(), errb.String())
	}
}
