package verify_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/ops"
	"github.com/andrewrong/foreman/internal/ops/hook"
	"github.com/andrewrong/foreman/internal/ops/verify"
)

const fxOpsToml = `schema = "foreman.ops/1"
base = "main"
[verify]
always = ["./always/..."]
[[verify.suite]]
name = "e2e"
packages = ["./e2e/..."]
when = ["internal/stage"]
`

// fxFiles is a small Go module: b depends on a, c is unrelated, always and e2e
// are the configured always-run and conditional suites, and internal/stage is
// the trigger path of the e2e suite.
func fxFiles() map[string]string {
	files := map[string]string{
		"go.mod":     "module example.test/fx\n\ngo 1.21\n",
		"ops.toml":   fxOpsToml,
		".gitignore": "ignored/\n",
	}
	pkg := func(name, body string) {
		files[name+"/"+name+".go"] = "package " + name + "\n\n" + body
		files[name+"/"+name+"_test.go"] = "package " + name + "\n\nimport \"testing\"\n\nfunc TestOk(t *testing.T) {}\n"
	}
	pkg("a", "func A() int { return 1 }\n")
	pkg("b", "import \"example.test/fx/a\"\n\nfunc B() int { return a.A() }\n")
	pkg("c", "func C() int { return 3 }\n")
	pkg("always", "func Always() {}\n")
	pkg("e2e", "func E2E() {}\n")
	files["internal/stage/stage.go"] = "package stage\n\nfunc S() {}\n"
	return files
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=Dev", "-c", "user.email=dev@users.noreply.example.test"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func writeFx(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// fxRepo is a repository with the fixture committed on main and a feature
// branch checked out.
func fxRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	writeFx(t, dir, files)
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "base")
	gitIn(t, dir, "checkout", "-q", "-b", "feature")
	return dir
}

func runVerifyCmd(t *testing.T, dir string, extra ...string) (code int, out string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	o := verify.Options{Dir: dir, Clk: clock.Real()}
	for _, a := range extra {
		switch a {
		case "--full":
			o.Full = true
		case "--plan":
			o.Plan = true
		default:
			t.Fatalf("unknown option %s", a)
		}
	}
	code = verify.Run(context.Background(), o, &stdout, &stderr)
	return code, stdout.String() + stderr.String()
}

const editA = "package a\n\nfunc A() int { return 2 }\n"

func TestVerifyTestsChangedAndDependents(t *testing.T) {
	dir := fxRepo(t, fxFiles())
	writeFx(t, dir, map[string]string{"a/a.go": editA})
	code, out := runVerifyCmd(t, dir, "--full")
	if code != 0 || !strings.Contains(out, "PASS verify") {
		t.Fatalf("verify = %d\n%s", code, out)
	}
	for _, want := range []string{"example.test/fx/a", "example.test/fx/b", "example.test/fx/always"} {
		if !strings.Contains(out, "ok  \t"+want) {
			t.Errorf("%s was not tested:\n%s", want, out)
		}
	}
	for _, not := range []string{"fx/c", "fx/e2e"} {
		if strings.Contains(out, not) {
			t.Errorf("%s must not be tested:\n%s", not, out)
		}
	}
}

func TestVerifyNeverRunsAllPackages(t *testing.T) {
	dir := fxRepo(t, fxFiles())
	writeFx(t, dir, map[string]string{"a/a.go": editA})
	_, out := runVerifyCmd(t, dir, "--plan")
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "go test") && strings.Contains(l, "./...") && !strings.Contains(l, "/...") {
			t.Fatalf("plan tests everything: %s", l)
		}
	}
	if !strings.Contains(out, "go test (GOMAXPROCS=2): ./always/... example.test/fx/a example.test/fx/b\n") {
		t.Fatalf("plan:\n%s", out)
	}
}

func TestVerifyConditionalSuiteTriggers(t *testing.T) {
	dir := fxRepo(t, fxFiles())
	writeFx(t, dir, map[string]string{"a/a.go": editA})
	if _, out := runVerifyCmd(t, dir, "--plan"); strings.Contains(out, "e2e") {
		t.Fatalf("e2e suite triggered by an unrelated change:\n%s", out)
	}
	writeFx(t, dir, map[string]string{"internal/stage/stage.go": "package stage\n\nfunc S() { _ = 1 }\n"})
	_, out := runVerifyCmd(t, dir, "--plan")
	if !strings.Contains(out, "suites: e2e") || !strings.Contains(out, "./e2e/...") {
		t.Fatalf("e2e suite not triggered by internal/stage:\n%s", out)
	}
	code, full := runVerifyCmd(t, dir, "--full")
	if code != 0 || !strings.Contains(full, "ok  \texample.test/fx/e2e") {
		t.Fatalf("e2e suite did not run (%d):\n%s", code, full)
	}
}

func TestVerifyPrivacyViolationFails(t *testing.T) {
	dir := fxRepo(t, fxFiles())
	leak := "see " + "/Us" + "ers/someone/project\n" // assembled at run time (privguard P2)
	writeFx(t, dir, map[string]string{"c/notes.md": leak})
	code, out := runVerifyCmd(t, dir)
	if code != 1 || !strings.HasPrefix(out, "FAIL verify: privacy failed") || !strings.Contains(out, "c/notes.md:1") {
		t.Fatalf("verify = %d\n%s", code, out)
	}
	if strings.Contains(out, "someone") {
		t.Fatalf("the output repeats the matched text:\n%s", out)
	}
}

func TestVerifyOutputBounded(t *testing.T) {
	files := fxFiles()
	files["ops.toml"] = fxOpsToml + "[[verify.step]]\nname = \"extra\"\nrun = [\"false\"]\n"
	dir := fxRepo(t, files)
	leak := strings.Repeat("see "+"/Us"+"ers/someone/project\n", 60)
	writeFx(t, dir, map[string]string{
		"c/notes.md": leak,
		"a/a.go":     "package a\n\nfunc A() int { return undefinedOne + undefinedTwo }\n",
		"c/c.go":     "package c\nfunc   C()int{return 3}\n",
	})
	code, out := runVerifyCmd(t, dir)
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if code != 1 || len(lines) > 20 || !strings.HasPrefix(lines[0], "FAIL verify: gofmt, build, privacy, extra failed") {
		t.Fatalf("verify = %d with %d lines:\n%s", code, len(lines), out)
	}
	logPath := lines[0][strings.LastIndex(lines[0], "log ")+4:]
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), "notes.md:"); n < 60 {
		t.Fatalf("the log should hold every finding, has %d notes.md lines", n)
	}
}

func TestVerifyStateRecordsTree(t *testing.T) {
	dir := fxRepo(t, fxFiles())
	writeFx(t, dir, map[string]string{"a/a.go": editA})
	if code, out := runVerifyCmd(t, dir); code != 0 {
		t.Fatalf("verify = %d\n%s", code, out)
	}
	ctx := context.Background()
	repo, err := ops.Locate(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	st, ok := ops.ReadState(filepath.Join(repo.GitDir, "foreman-ops"))
	tree, _ := repo.TreeHash(ctx)
	if !ok || !st.Pass || st.Tree != tree {
		t.Fatalf("state = %+v ok=%v, tree %s", st, ok, tree)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "change a")
	if again, _ := repo.TreeHash(ctx); again != tree {
		t.Fatalf("committing changed the tree hash: %s vs %s", again, tree)
	}
	writeFx(t, dir, map[string]string{"a/a.go": "package a\n\nfunc A() int { return 3 }\n"})
	if changed, _ := repo.TreeHash(ctx); changed == tree {
		t.Fatal("an edit left the tree hash unchanged")
	}
}

// hookCode runs the pre-commit hook of "foreman hook pre-commit" with the Claude Code hook JSON on
// standard input.
func hookCode(t *testing.T, dir, command string) (int, string) {
	t.Helper()
	payload := `{"tool_name":"Bash","cwd":"` + dir + `","tool_input":{"command":"` + strings.ReplaceAll(command, `"`, `\"`) + `"}}`
	var stderr bytes.Buffer
	code := hook.PreCommit(context.Background(), strings.NewReader(payload), ".", &stderr)
	return code, stderr.String()
}

func TestHookPreCommitBlocksStaleTree(t *testing.T) {
	dir := fxRepo(t, fxFiles())
	writeFx(t, dir, map[string]string{"a/a.go": editA})
	const commit = `git commit -m "change a"`
	gitIn(t, dir, "add", "-A")
	code, msg := hookCode(t, dir, commit)
	if code != 2 || strings.Count(msg, "\n") != 1 || !strings.Contains(msg, "has not been run") {
		t.Fatalf("before verify: %d %q", code, msg)
	}
	if c, out := runVerifyCmd(t, dir); c != 0 {
		t.Fatalf("verify = %d\n%s", c, out)
	}
	if code, msg := hookCode(t, dir, commit); code != 0 {
		t.Fatalf("after a passing verify: %d %q", code, msg)
	}
	writeFx(t, dir, map[string]string{"a/a.go": "package a\n\nfunc A() int { return 3 }\n"})
	gitIn(t, dir, "add", "-A")
	if code, msg := hookCode(t, dir, commit); code != 2 || !strings.Contains(msg, "changed since") {
		t.Fatalf("stale tree: %d %q", code, msg)
	}
	writeFx(t, dir, map[string]string{"a/a.go": "package a\n\nfunc A() int { return undefinedOne }\n"})
	if c, _ := runVerifyCmd(t, dir); c != 1 {
		t.Fatalf("a broken tree verified: %d", c)
	}
	gitIn(t, dir, "add", "-A")
	if code, msg := hookCode(t, dir, commit); code != 2 || !strings.Contains(msg, "last foreman verify failed") {
		t.Fatalf("failed verify: %d %q", code, msg)
	}
}

func TestHookIgnoresOtherCommands(t *testing.T) {
	dir := fxRepo(t, fxFiles())
	for _, cmd := range []string{"go test ./a/...", "git status", `echo "git commit"`, "git log --oneline"} {
		if code, msg := hookCode(t, dir, cmd); code != 0 {
			t.Errorf("%q blocked: %d %q", cmd, code, msg)
		}
	}
	files := fxFiles()
	delete(files, "ops.toml")
	plain := fxRepo(t, files)
	if code, msg := hookCode(t, plain, "git commit -m x"); code != 0 {
		t.Errorf("a repository without ops.toml was blocked: %d %q", code, msg)
	}
}

func TestVerifyDeletedPackageFailsImporter(t *testing.T) {
	dir := fxRepo(t, fxFiles())
	if err := os.RemoveAll(filepath.Join(dir, "a")); err != nil {
		t.Fatal(err)
	}
	_, out := runVerifyCmd(t, dir, "--plan")
	if !strings.Contains(out, "example.test/fx/b") {
		t.Fatalf("the importer of the deleted package is not in the plan:\n%s", out)
	}
	code, out := runVerifyCmd(t, dir)
	if code != 1 || !strings.HasPrefix(out, "FAIL verify") {
		t.Fatalf("verify = %d after deleting an imported package\n%s", code, out)
	}
}

func TestHookBlocksPartiallyStagedTree(t *testing.T) {
	dir := fxRepo(t, fxFiles())
	writeFx(t, dir, map[string]string{"a/a.go": editA, "c/c.go": "package c\n\nfunc C() int { return 4 }\n"})
	if c, out := runVerifyCmd(t, dir); c != 0 {
		t.Fatalf("verify = %d\n%s", c, out)
	}
	gitIn(t, dir, "add", "a/a.go") // c/c.go stays unstaged: the commit is not what verify tested
	if code, msg := hookCode(t, dir, `git commit -m "only a"`); code != 2 || !strings.Contains(msg, "staged") {
		t.Fatalf("partial stage: %d %q", code, msg)
	}
	gitIn(t, dir, "add", "-A")
	if code, msg := hookCode(t, dir, `git commit -m "all"`); code != 0 {
		t.Fatalf("fully staged tree blocked: %d %q", code, msg)
	}
}

func TestHookAllowsStageAllAndCommit(t *testing.T) {
	dir := fxRepo(t, fxFiles())
	writeFx(t, dir, map[string]string{"a/a.go": editA})
	if c, out := runVerifyCmd(t, dir); c != 0 {
		t.Fatalf("verify = %d\n%s", c, out)
	}
	for _, cmd := range []string{
		`git add -A && git commit -m "x"`,
		`git add --all; git commit -m x`,
		`git add . && git commit -m x`,
		`git commit -am "x"`,
		`git commit -a -m x`,
		`git commit --all -m x`,
	} {
		if code, msg := hookCode(t, dir, cmd); code != 0 {
			t.Errorf("%q blocked after verify: %d %q", cmd, code, msg)
		}
	}
	// A plain commit with nothing staged is still judged by the index.
	if code, _ := hookCode(t, dir, `git commit -m x`); code != 2 {
		t.Errorf("plain commit with an unstaged change: %d", code)
	}
	writeFx(t, dir, map[string]string{"a/a.go": "package a\n\nfunc A() int { return 9 }\n"})
	for _, cmd := range []string{`git add -A && git commit -m "x"`, `git commit -am "x"`, `git add -A; git -C . commit -m x`} {
		if code, msg := hookCode(t, dir, cmd); code != 2 || !strings.Contains(msg, "changed since") {
			t.Errorf("%q after an edit: %d %q", cmd, code, msg)
		}
	}
	// Staging after the commit in the text does not count.
	if code, _ := hookCode(t, dir, `git commit -m x && git add -A`); code != 2 {
		t.Errorf("commit before add was treated as staging everything: %d", code)
	}
}
