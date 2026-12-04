package check

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// scriptRepo is a git repository whose first commit is the default branch
// (refs/foreman/default) and whose HEAD is one more commit with change applied.
func scriptRepo(t *testing.T, base, change map[string]string) (repo string, git func(args ...string) string) {
	t.Helper()
	repo = t.TempDir()
	git = func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@users.noreply.example", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(files map[string]string) {
		for name, body := range files {
			p := filepath.Join(repo, name)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	git("init", "-q")
	write(base)
	git("add", "-A")
	git("commit", "-q", "--allow-empty", "-m", "base")
	git("update-ref", "refs/foreman/default", git("rev-parse", "HEAD"))
	write(change)
	git("add", "-A")
	git("commit", "-q", "--allow-empty", "-m", "work")
	return repo, git
}

// runScript writes the script of req into a fresh run directory and runs it
// the way "foreman l0 run" does.
func runScript(t *testing.T, repo string, req ScriptRequest) (out string, code int, runDir string) {
	t.Helper()
	runDir = t.TempDir()
	req.Repo, req.RunDir, req.BaseRef = repo, runDir, "refs/foreman/default"
	if _, err := WriteScript(req, "/unused/foreman"); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	code = RunL0Script(context.Background(), filepath.Join(runDir, L0PlanFile), &buf)
	return buf.String(), code, runDir
}

// test:l0-script-runs-check-commands (D-221, D-222): the script runs the
// commands the check stage plans, in its order (configured commands, then the
// project-wide [[ci]] ones), keeps going after a failure so one run reports all
// of them, exits 1 when any failed, and keeps the full output in l0-check.log;
// {base_sha} is the merge base with the default branch ref.
func TestL0ScriptRunsCheckCommands(t *testing.T) {
	repo, git := scriptRepo(t, map[string]string{"a.txt": "a"}, map[string]string{"b.txt": "b"})
	base := git("rev-parse", "refs/foreman/default")
	wide := [][]string{{"sh", "-c", `echo wide "$1" it\'s; exit 4`, "x", "{base_sha}"}, {"sh", "-c", "echo wide-last"}}
	out, code, runDir := runScript(t, repo, ScriptRequest{
		Commands: [][]string{{"sh", "-c", "echo first"}, {"sh", "-c", "echo second-detail; exit 3"}},
		Override: map[string]model.ProfileOverride{model.ProjectWide: {L0: &wide}},
	})
	if code != 1 {
		t.Errorf("exit = %d, want 1\n%s", code, out)
	}
	order := []string{"ok     sh -c echo first", "FAILED (exit 3)", "FAILED (exit 4)", "ok     sh -c echo wide-last", "second-detail", "wide " + base + " it's", "2 of 4 command(s) failed"}
	at := 0
	for _, w := range order {
		i := strings.Index(out[at:], w)
		if i < 0 {
			t.Fatalf("%q missing or out of order after offset %d:\n%s", w, at, out)
		}
		at += i + len(w)
	}
	logged, err := os.ReadFile(filepath.Join(runDir, L0CheckLog))
	if err != nil || !strings.Contains(string(logged), "first") || !strings.Contains(string(logged), "-> exit 4") {
		t.Errorf("log: %v\n%s", err, logged)
	}

	out, code, _ = runScript(t, repo, ScriptRequest{Commands: [][]string{{"true"}}})
	if code != 0 || !strings.Contains(out, "all 1 command(s) passed") {
		t.Errorf("passing script: exit %d\n%s", code, out)
	}
}

// test:l0-script-summary-survives-tail (D-222): with several long failures, the
// last 30 lines of the output (a session piping the script through tail -30)
// still name every failed command, while the full output is in the log.
func TestL0ScriptSummarySurvivesTail(t *testing.T) {
	repo, _ := scriptRepo(t, map[string]string{"a.txt": "a"}, map[string]string{"b.txt": "b"})
	noisy := func(tag string, exit string) []string {
		return []string{"sh", "-c", `i=0; while [ $i -lt 120 ]; do echo noise-` + tag + `-$i; i=$((i+1)); done; exit ` + exit, "fail-" + tag}
	}
	out, code, runDir := runScript(t, repo, ScriptRequest{Commands: [][]string{noisy("a", "1"), {"true"}, noisy("b", "2"), noisy("c", "3")}})
	if code != 1 {
		t.Fatalf("exit %d", code)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	last := strings.Join(lines[max(0, len(lines)-30):], "\n")
	for _, tag := range []string{"fail-a", "fail-b", "fail-c", "3 of 4 command(s) failed"} {
		if !strings.Contains(last, tag) {
			t.Errorf("tail -30 lacks %q:\n%s", tag, last)
		}
	}
	if !strings.Contains(last, "noise-c-119") {
		t.Errorf("tail -30 lacks the end of the last failure's output:\n%s", last)
	}
	logged, _ := os.ReadFile(filepath.Join(runDir, L0CheckLog))
	if !strings.Contains(string(logged), "noise-a-0\n") || strings.Contains(out, "noise-a-0\n") {
		t.Errorf("the log must hold the first line of the output and the summary must not")
	}
}

// test:l0-script-skips-untouched-roots (D-222): the script plans over the files
// changed at run time like the check stage, so a root nothing touched is skipped
// and {affected_go_packages} names the touched packages only; editing another
// root in the working tree (uncommitted) brings it in.
func TestL0ScriptSkipsUntouchedRoots(t *testing.T) {
	base := seedMultiLang()
	base["go.mod"] = "module example.test/m\n\ngo 1.21\n"
	base["pb/b.go"] = "package pb\n\nfunc B() int { return 2 }\n"
	repo, _ := scriptRepo(t, base, map[string]string{"pa/a.go": "package pa\n\nfunc A() int { return 3 }\n"})
	req := ScriptRequest{Profiles: testProfiles()}
	out, code, runDir := runScript(t, repo, req)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	logged, _ := os.ReadFile(filepath.Join(runDir, L0CheckLog))
	for _, want := range []string{"go-l0 dir=" + filepath.Base(repo) + " args=./pa", "l0 typescript web: untouched"} {
		if !strings.Contains(string(logged), want) {
			t.Errorf("log lacks %q:\n%s", want, logged)
		}
	}
	if strings.Contains(string(logged), "ts-") || strings.Contains(string(logged), "./pb") {
		t.Errorf("an untouched root or package ran:\n%s", logged)
	}

	if err := os.WriteFile(filepath.Join(repo, "web/src/a.ts"), []byte("export const a = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, code, runDir = runScript(t, repo, req); code != 0 {
		t.Fatalf("second run exit %d", code)
	}
	logged, _ = os.ReadFile(filepath.Join(runDir, L0CheckLog))
	if !strings.Contains(string(logged), "ts-tsc dir=web") {
		t.Errorf("an edited root did not run:\n%s", logged)
	}
}

// test:l0-script-without-commands-passes (D-221): a project with no L0
// commands gets a script that exits 0 and is not held to it by the gate.
func TestL0ScriptWithoutCommandsPasses(t *testing.T) {
	repo, _ := scriptRepo(t, map[string]string{"a.txt": "a"}, map[string]string{"b.txt": "b"})
	out, code, runDir := runScript(t, repo, ScriptRequest{})
	if code != 0 {
		t.Errorf("exit %d\n%s", code, out)
	}
	if p, _ := L0Gate(context.Background(), runDir, ""); p != "" {
		t.Errorf("gate over a project without commands: %s", p)
	}
}

// test:l0-script-runs-privacy-gate (D-242): the coder's own L0 run also runs
// the built-in privguard rules over its commits, so a refusal shows before the
// hand-off: the file and rule are named, a later commit that deletes the value
// does not clear it (the scan is per commit), the gate holds the result to it,
// and rewriting the commit passes.
func TestL0ScriptRunsPrivacyGate(t *testing.T) {
	digest := strings.Join([]string{"gh", "p_", "R7kQ2mX9vL4tP8wZ", "3bN6cD1fG5hJ0sA2", "yU9a"}, "") // built at run time: the gate would refuse this file otherwise
	repo, git := scriptRepo(t, map[string]string{"a.txt": "a"}, map[string]string{"rules.txt": "token: " + digest + "\n"})
	out, code, runDir := runScript(t, repo, ScriptRequest{Privacy: true})
	if code != 1 {
		t.Fatalf("exit = %d, want 1\n%s", code, out)
	}
	for _, w := range []string{"FAILED (exit 1) privguard", "rules.txt@", "github-pat", "Every commit is scanned on its own"} {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q:\n%s", w, out)
		}
	}
	if strings.Contains(out, digest[:16]) {
		t.Errorf("output holds the matched value:\n%s", out)
	}
	if p, _ := L0Gate(context.Background(), runDir, ""); p == "" {
		t.Error("the gate let a result through after a refused privacy scan")
	}

	git("rm", "-q", "rules.txt")
	git("commit", "-q", "-m", "delete it")
	if _, code, _ = runScript(t, repo, ScriptRequest{Privacy: true}); code != 1 {
		t.Errorf("exit = %d after a deleting commit on top, want 1 (the scan is per commit)", code)
	}

	git("reset", "-q", "--soft", "HEAD~2")
	git("commit", "-q", "--allow-empty", "-m", "work without it")
	if out, code, _ = runScript(t, repo, ScriptRequest{Privacy: true}); code != 0 {
		t.Errorf("exit = %d after the commit was rewritten, want 0\n%s", code, out)
	}
}
