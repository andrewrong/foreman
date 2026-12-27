package draft

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/andrewrong/foreman/internal/app/rehearse"
	"github.com/andrewrong/foreman/internal/testkit"
)

// accCall is one command the fake runner was asked to run.
type accCall struct {
	dir  string
	env  []string
	argv []string
}

// accFake replaces the draft check's tool environment (D-420): mise, the clean
// checkout and the process runner.
type accFake struct {
	mu      sync.Mutex
	calls   []accCall
	results map[string]accResult // by the shell command string
	mise    string
	miseErr error
	coErr   error
	dir     string // the checkout every Checkout call returns
	acc     rehearse.Acc
}

type accResult struct {
	out  string
	exit int
	err  error
}

func newAccFake(t *testing.T) *accFake {
	t.Helper()
	f := &accFake{results: map[string]accResult{}, mise: "/opt/mise/bin/mise", dir: t.TempDir()}
	testkit.WriteFile(t, filepath.Join(f.dir, "mise.toml"), miseGo)
	f.acc = rehearse.Acc{
		Environ: func() []string {
			return []string{"PATH=/usr/bin:/bin", "HOME=/h", "GOROOT=/keeper/go", "GOTOOLCHAIN=go1.99", "MISE_DATA_DIR=/x", "__MISE_DIFF=y"}
		},
		LookMise: func() (string, error) { return f.mise, f.miseErr },
		Checkout: func(context.Context, []string, string) (string, func(), error) {
			return f.dir, func() {}, f.coErr
		},
		Exec: func(_ context.Context, dir string, env, argv []string) (string, int, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(argv) == 3 && argv[1] == "ls" { // the missing-tool query is not a command of the draft
				return "", 0, nil
			}
			f.calls = append(f.calls, accCall{dir, env, argv})
			r := f.results[argv[len(argv)-1]]
			return r.out, r.exit, r.err
		},
	}
	return f
}

// check is `foreman draft check` with the fake environment.
func (f *accFake) check(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Run(os.Getenv("FOREMAN_HOME"), f.acc, append([]string{"check"}, args...), &out, &errb)
	return code, out.String(), errb.String()
}

func (f *accFake) callFor(cmd string) (accCall, bool) {
	for _, c := range f.calls {
		if c.argv[len(c.argv)-1] == cmd {
			return c, true
		}
	}
	return accCall{}, false
}

// test:draft-check-runs-acceptance-via-mise (D-420): a program that is not on
// PATH but that mise.toml provides is run, not skipped: the runner receives
// `mise exec -- <shell> -c <command>` in the checkout, with the keeper's
// toolchain variables stripped.
func TestDraftCheckRunsAcceptanceViaMise(t *testing.T) {
	f := newAccFake(t)
	wiringHome(t, plainProjectTOML)
	const cmd = "go build ./... && go vet ./... && go test ./..."
	code, out, _ := f.check(t, accDraft(t, cmd))
	if code != 0 || !strings.Contains(out, ": ok") {
		t.Fatalf("code %d, stdout %q", code, out)
	}
	if strings.Contains(out, "acceptance commands were not run") {
		t.Errorf("a command not on PATH must not be skipped: %q", out)
	}
	c, ok := f.callFor(cmd)
	if !ok {
		t.Fatalf("the runner never got %q: %+v", cmd, f.calls)
	}
	if len(c.argv) < 4 || c.argv[0] != "/opt/mise/bin/mise" || c.argv[1] != "exec" || c.argv[2] != "--" {
		t.Errorf("argv = %q, want mise exec -- ...", c.argv)
	}
	if c.dir != f.dir {
		t.Errorf("ran in %q, want the checkout %q", c.dir, f.dir)
	}
	env := strings.Join(c.env, "\n")
	for _, bad := range []string{"GOROOT=", "GOTOOLCHAIN=go1.99", "MISE_DATA_DIR=", "__MISE_DIFF="} {
		if strings.Contains(env, bad) {
			t.Errorf("env keeps %q: %q", bad, env)
		}
	}
	for _, want := range []string{"GOTOOLCHAIN=local", "PATH=/usr/bin:/bin"} {
		if !strings.Contains(env, want) {
			t.Errorf("env lacks %q: %q", want, env)
		}
	}
	if !strings.Contains(out, "A1") || !strings.Contains(out, "passes") {
		t.Errorf("output does not report the item: %q", out)
	}
	// The owner's global mise tools must not be resolved: only mise.toml counts.
	var global string
	for _, kv := range c.env {
		if v, ok := strings.CutPrefix(kv, "MISE_GLOBAL_CONFIG_FILE="); ok {
			global = v
		}
	}
	if fi, err := os.Stat(global); global == "" || err != nil || fi.Size() != 0 {
		t.Errorf("MISE_GLOBAL_CONFIG_FILE = %q, want an empty existing file (%v)", global, err)
	}
}

// test:draft-check-acceptance-base-failure-shown (D-420): the command can fail
// on the base branch because the change is not made yet. The draft stays ok;
// the output names the item, shows the last 10 lines and says what a failure
// unrelated to the change means.
func TestDraftCheckAcceptanceBaseFailureShown(t *testing.T) {
	f := newAccFake(t)
	wiringHome(t, plainProjectTOML)
	const cmd = "go build ./..."
	var lines []string
	for i := 1; i <= 15; i++ {
		lines = append(lines, fmt.Sprintf("line-%02d", i))
	}
	lines[14] = "server.go:29:12: pattern ui/generated/*: no matching files found"
	f.results[cmd] = accResult{out: strings.Join(lines, "\n") + "\n", exit: 1}
	code, out, _ := f.check(t, accDraft(t, cmd))
	if code != 0 || !strings.Contains(out, ": ok") {
		t.Fatalf("a base failure must not reject: code %d, stdout %q", code, out)
	}
	for _, want := range []string{"A1", "line-06", "line-14", "no matching files found", "缺少", "准备步骤"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q: %q", want, out)
		}
	}
	if strings.Contains(out, "line-05") {
		t.Errorf("only the last 10 lines belong in the output: %q", out)
	}
	// D-531: foreman installs the dependencies; the hint must not send the
	// author to write an install into the command.
	if !strings.Contains(out, "foreman 自行安装依赖") || strings.Contains(out, "安装依赖等") {
		t.Errorf("hint must say foreman installs the dependencies, not list them as a setup step: %q", out)
	}
}

// test:draft-check-acceptance-env-unbuildable-reports-reason (D-420): when the
// tool environment cannot be built the check says it could not run, why, and
// fails (the spec leaves the exit code open, so the check does not pass).
func TestDraftCheckAcceptanceEnvUnbuildableReportsReason(t *testing.T) {
	f := newAccFake(t)
	wiringHome(t, plainProjectTOML)
	f.miseErr = errors.New("executable file not found in $PATH")
	code, out, _ := f.check(t, accDraft(t, "go test ./..."))
	if code != 1 {
		t.Errorf("code %d, want 1; stdout %q", code, out)
	}
	for _, want := range []string{"could not run", "mise", "executable file not found"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q: %q", want, out)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("nothing may run without the environment: %+v", f.calls)
	}

	f.miseErr = nil
	f.coErr = errors.New("clone failed: repository not found")
	code, out, _ = f.check(t, accDraft(t, "go test ./..."))
	if code != 1 || !strings.Contains(out, "could not run") || !strings.Contains(out, "clone failed") {
		t.Errorf("checkout failure: code %d, stdout %q", code, out)
	}

	f.coErr = nil
	f.results["go test ./..."] = accResult{err: errors.New("fork/exec /bin/sh: no such file")}
	code, out, _ = f.check(t, accDraft(t, "go test ./..."))
	if code != 1 || !strings.Contains(out, "could not run") || !strings.Contains(out, "could not be started") {
		t.Errorf("command not startable: code %d, stdout %q", code, out)
	}
}

// test:draft-check-acceptance-no-mise-toml-plain-path (D-420): a project whose
// base branch has no mise.toml is not rejected: the commands run with the same
// stripped environment on the plain PATH, without mise, and one line says so.
func TestDraftCheckAcceptanceNoMiseTomlPlainPath(t *testing.T) {
	f := newAccFake(t)
	wiringHome(t, plainProjectTOML)
	if err := os.Remove(filepath.Join(f.dir, "mise.toml")); err != nil {
		t.Fatal(err)
	}
	f.miseErr = errors.New("executable file not found in $PATH") // mise is not needed here
	const cmd = "go build ./..."
	f.results[cmd] = accResult{out: "boom\n", exit: 1}
	code, out, _ := f.check(t, accDraft(t, cmd))
	if code != 0 || !strings.Contains(out, ": ok") {
		t.Fatalf("code %d, stdout %q", code, out)
	}
	if !strings.Contains(out, "no mise.toml") || !strings.Contains(out, "plain PATH") {
		t.Errorf("no notice: %q", out)
	}
	c, ok := f.callFor(cmd)
	if !ok {
		t.Fatalf("command not run: %q", out)
	}
	if got := strings.Join(c.argv, " "); got != "/bin/sh -c "+cmd {
		t.Errorf("argv %q, want the shell alone", got)
	}
	env := strings.Join(c.env, "\n")
	for _, bad := range []string{"GOROOT=", "GOTOOLCHAIN=go1.99", "MISE_DATA_DIR=", "__MISE_DIFF="} {
		if strings.Contains(env, bad) {
			t.Errorf("env still has %s: %q", bad, env)
		}
	}
	if !strings.Contains(env, "GOTOOLCHAIN=local") {
		t.Errorf("env lacks GOTOOLCHAIN=local: %q", env)
	}
	if !strings.Contains(out, "fails on the base branch") || !strings.Contains(out, "| boom") {
		t.Errorf("base failure not shown: %q", out)
	}
}

// test:draft-check-acceptance-clean-checkout (D-420): the commands run in a
// checkout of the project's base branch made by git, so a gitignored file of the
// live project directory (a generated directory, say) is not there.
func TestDraftCheckAcceptanceCleanCheckout(t *testing.T) {
	repo := t.TempDir()
	testkit.Git(t, repo, "init", "-q", "-b", "dev/v1")
	testkit.WriteFiles(t, repo, map[string]string{".gitignore": "gen/\n", "mise.toml": "[tools]\n", "main.go": "package x\n"})
	testkit.Git(t, repo, "add", ".")
	testkit.Git(t, repo, "commit", "-q", "-m", "base")
	testkit.WriteFile(t, filepath.Join(repo, "gen", "generated.txt"), "x")

	f := realCheckoutFake(t, repo)
	var seen struct{ dir, tracked, ignored string }
	f.acc.Exec = func(_ context.Context, dir string, _, _ []string) (string, int, error) {
		seen.dir = dir
		if _, err := os.Stat(filepath.Join(dir, "main.go")); err == nil {
			seen.tracked = "present"
		}
		if _, err := os.Stat(filepath.Join(dir, "gen", "generated.txt")); err == nil {
			seen.ignored = "present"
		}
		return "", 0, nil
	}
	code, out, _ := f.check(t, accDraft(t, "go build ./..."))
	if code != 0 {
		t.Fatalf("code %d, stdout %q", code, out)
	}
	if seen.dir == "" || seen.dir == repo {
		t.Fatalf("must run in a checkout, not the live directory: %q", seen.dir)
	}
	if seen.tracked != "present" || seen.ignored != "" {
		t.Errorf("tracked %q, ignored %q: want tracked files only", seen.tracked, seen.ignored)
	}
	if _, err := os.Stat(seen.dir); err == nil {
		t.Errorf("the checkout %q is left behind", seen.dir)
	}
}

// test:draft-check-acceptance-no-match-not-passes (D-644): on the base branch a
// vitest -t selector normally matches nothing and exits 0; the draft check says
// so instead of "passes", and keeps the draft ok.
func TestDraftCheckAcceptanceNoMatchNotPasses(t *testing.T) {
	f := newAccFake(t)
	wiringHome(t, plainProjectTOML)
	const cmd = "pnpm exec vitest run -t 'adds phantom'"
	f.results[cmd] = accResult{out: "      Tests  4 skipped (4)\n"}
	code, out, _ := f.check(t, accDraft(t, cmd))
	if code != 0 || !strings.Contains(out, ": ok") {
		t.Fatalf("code %d, stdout %q", code, out)
	}
	if !strings.Contains(out, "acceptance A1: matches no test yet on the base branch (-t adds phantom)") || strings.Contains(out, "A1: passes") {
		t.Errorf("output: %q", out)
	}
}
