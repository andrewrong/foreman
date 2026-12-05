package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/api/server"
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
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stagecheck.WriteScript(req, self); err != nil {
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

// test:l0-unavailable-degrades-to-advice (D-222 ⑥): when the script cannot run
// at all (foreman is not executable where the session is, or the plan is
// unreadable) the result check lets the result through with a warning, and does
// not reject every result for a broken wiring.
func TestL0UnavailableDegradesToAdvice(t *testing.T) {
	ok := strings.Replace(validResult, `"discoveries":[{"kind":"answer","text":"x","evidence":{"file":"nope"}}]`, `"notes":"n"`, 1)
	_, runDir := l0Session(t, [][]string{{"true"}})
	// The session's shell cannot start foreman: the script records that itself.
	plan, err := os.ReadFile(filepath.Join(runDir, stagecheck.L0PlanFile))
	if err != nil {
		t.Fatal(err)
	}
	req := stagecheck.ScriptRequest{}
	if err := json.Unmarshal(plan, &req); err != nil {
		t.Fatal(err)
	}
	script, err := stagecheck.WriteScript(req, filepath.Join(t.TempDir(), "missing-foreman"))
	if err != nil {
		t.Fatal(err)
	}
	if code, msg := checkResult(t, runDir, ok); code != 0 || !strings.Contains(msg, "unavailable") {
		t.Errorf("a binary that is not executable: exit %d, %q", code, msg)
	}
	_ = os.Remove(filepath.Join(runDir, stagecheck.L0StateFile))
	out, err := exec.Command("/bin/sh", script).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "L0 unavailable") {
		t.Fatalf("script over a missing binary: %v\n%s", err, out)
	}
	if code, msg := checkResult(t, runDir, ok); code != 0 || !strings.Contains(msg, "unavailable") {
		t.Errorf("after the script could not start foreman: exit %d, %q", code, msg)
	}

	// A plan the binary cannot read is the same: unavailable, not failed.
	_ = os.Remove(filepath.Join(runDir, stagecheck.L0StateFile))
	bad := filepath.Join(runDir, "bad.json")
	if err := os.WriteFile(bad, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	var o, e bytes.Buffer
	if code := run([]string{"l0", "run", bad}, &o, &e); code != 2 {
		t.Fatalf("bad plan: exit %d", code)
	}
	if code, msg := checkResult(t, runDir, ok); code != 0 || !strings.Contains(msg, "unavailable") {
		t.Errorf("after an unreadable plan: exit %d, %q", code, msg)
	}
}

// test:l0-try-command-reaches-daemon (D-324): "foreman l0 try <project> --
// <argv...>" sends the project and the whole argv (flags included) to the
// daemon over its socket and prints the report; without "--" and a command it
// is a usage error and sends nothing.
func TestL0TryCommandReachesDaemon(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "fmt")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("FOREMAN_HOME", home)
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var gotProject string
	var gotArgv []string
	reply := "试跑 demo @ abc：go\n退出码：1（失败）\nexample.test/alpha：TestNet"
	src := server.Source{L0Try: func(_ context.Context, p string, argv []string) (string, error) {
		gotProject, gotArgv = p, argv
		return reply, nil
	}}
	go func() { defer close(done); _ = server.Serve(ctx, ln, src.Handler()) }()
	defer func() { cancel(); <-done }()

	var out, errb bytes.Buffer
	if code := run([]string{"l0", "try", "demo", "--", "go", "test", "-tags", "pg", "./..."}, &out, &errb); code != 1 {
		t.Fatalf("failing report: exit %d, want 1: %s", code, errb.String())
	}
	if gotProject != "demo" || strings.Join(gotArgv, " ") != "go test -tags pg ./..." {
		t.Errorf("daemon got %q %v", gotProject, gotArgv)
	}
	if !strings.Contains(out.String(), "example.test/alpha：TestNet") {
		t.Errorf("report not printed: %q", out.String())
	}
	// A passing report exits 0.
	reply = "试跑 demo @ abc：true\n退出码：0（通过）\n"
	out.Reset()
	if code := run([]string{"l0", "try", "demo", "--", "true"}, &out, &errb); code != 0 {
		t.Errorf("passing report: exit %d, want 0", code)
	}
	gotProject = ""
	for _, bad := range [][]string{{"l0", "try", "demo"}, {"l0", "try", "demo", "--"}, {"l0", "try", "go", "test"}} {
		out.Reset()
		errb.Reset()
		if code := run(bad, &out, &errb); code != 2 || gotProject != "" {
			t.Errorf("%v: exit %d, daemon project %q", bad, code, gotProject)
		}
	}
}

// test:result-check-waiver-names-command (D-224 3): after a failing L0 run, a
// result with a waiver that does not name the failing command is rejected by
// "foreman result check"; one that names it passes.
func TestResultCheckWaiverNamesCommand(t *testing.T) {
	_, runDir := l0Session(t, [][]string{{"sh", "-c", "exit 3"}})
	var out, errb bytes.Buffer
	if code := run([]string{"l0", "run", filepath.Join(runDir, stagecheck.L0PlanFile)}, &out, &errb); code != 1 {
		t.Fatalf("failing script exit %d", code)
	}
	ok := strings.Replace(validResult, `"discoveries":[{"kind":"answer","text":"x","evidence":{"file":"nope"}}]`, `"notes":"n"`, 1)
	waive := func(reason string) string {
		return strings.Replace(ok, `"notes":"n"`, `"notes":"n","l0_waiver":"`+reason+`"`, 1)
	}
	if code, msg := checkResult(t, runDir, waive("the environment is broken")); code != 1 || !strings.Contains(msg, "names the failing command") {
		t.Errorf("waiver without the command: exit %d, %q", code, msg)
	}
	if code, msg := checkResult(t, runDir, waive("sh cannot run here: sandbox denies it")); code != 0 {
		t.Errorf("waiver naming the command: exit %d, %q", code, msg)
	}
}
