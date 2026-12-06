package gate

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/ops/ship"
)

func gitEnv() []string {
	return []string{
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid",
	}
}

// repo is a throwaway git repository holding a tiny Go module.
type repo struct {
	t   *testing.T
	dir string
	out *bytes.Buffer
	g   *Gate
}

func newRepo(t *testing.T) *repo {
	t.Helper()
	r := &repo{t: t, dir: t.TempDir(), out: &bytes.Buffer{}}
	r.git("init", "-q", "-b", "dev/v1")
	r.write("go.mod", "module example.com/t\n\ngo 1.21\n")
	r.write("a/a.go", "package a\n\nfunc A() int { return 1 }\n")
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "base")
	r.g = New(Config{Dir: r.dir, Env: gitEnv(), Out: r.out})
	return r
}

func (r *repo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	cmd.Env = append(os.Environ(), gitEnv()...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *repo) write(rel, body string) {
	r.t.Helper()
	p := filepath.Join(r.dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// branch commits the files on a new branch off the current HEAD and returns
// the gate input for it with HEAD back at the merge base.
func (r *repo) branch(name, msg string, files map[string]string) ship.GateInput {
	r.t.Helper()
	base := r.git("rev-parse", "HEAD")
	r.git("checkout", "-q", "-b", name)
	for f, b := range files {
		r.write(f, b)
	}
	r.git("add", "-A")
	r.git("commit", "-q", "-m", msg)
	r.git("checkout", "-q", "dev/v1")
	return ship.GateInput{Base: base, Branches: []ship.Branch{{Name: name, MergeBase: base}}, Skip: map[string]bool{}}
}

func (r *repo) merge(in ship.GateInput) {
	r.t.Helper()
	r.git("merge", "-q", "--no-ff", "-m", "merge", in.Branches[0].Name)
}

// test:ship-gate-fast (D-267): the fast gate stops on unformatted tracked Go,
// a build error and a privacy hit, and names the failing step in its error.
func TestShipGateFast(t *testing.T) {
	r := newRepo(t)
	in := r.branch("task/ok", "ok", map[string]string{"a/b.go": "package a\n\nfunc B() int { return 2 }\n"})
	r.merge(in)
	if err := r.g.Fast(context.Background(), in); err != nil {
		t.Fatalf("clean tree: %v\n%s", err, r.out)
	}
	r.write("a/c.go", "package a\nfunc  C() int {return 3}\n")
	r.git("add", "-A")
	if err := r.g.Fast(context.Background(), in); err == nil || !strings.Contains(err.Error(), "gofmt") || !strings.Contains(err.Error(), "a/c.go") {
		t.Errorf("unformatted file: err = %v", err)
	}
	r.write("a/c.go", "package a\n\nfunc C() int { return undefinedName }\n")
	r.git("add", "-A")
	if err := r.g.Fast(context.Background(), in); err == nil || !strings.Contains(err.Error(), "go build") {
		t.Errorf("build error: err = %v", err)
	}
	r.write("a/c.go", "package a\n\n// "+"/Vol"+"umes/disk/x\nfunc C() int { return 3 }\n")
	r.git("add", "-A")
	if err := r.g.Fast(context.Background(), in); err == nil || !strings.Contains(err.Error(), "privacy") {
		t.Errorf("privacy hit: err = %v", err)
	}
}

// test:ship-gate-size-report (D-267): the size report lists added and removed
// lines per branch and flags a package over its C-03 limit, but never blocks.
func TestShipGateSizeReport(t *testing.T) {
	r := newRepo(t)
	big := "package a\n" + strings.Repeat("// filler\n", 3100)
	in := r.branch("task/big", "big", map[string]string{"a/big.go": big})
	r.merge(in)
	if err := r.g.size(context.Background(), in); err != nil {
		t.Fatalf("size must never block: %v", err)
	}
	out := r.out.String()
	if !strings.Contains(out, "task/big: non-test go +3101") || !strings.Contains(out, "OVER LIMIT") {
		t.Errorf("report:\n%s", out)
	}
}

// stubDeadcode writes a fake deadcode binary that prints a different report in
// the base worktree than in the merged tree, as the real tool would.
func stubDeadcode(t *testing.T, headExtra string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "deadcode")
	script := "#!/bin/sh\ncase \"$(pwd)\" in\n*deadgate*) echo 'a/a.go:3:6: unreachable func: Old';;\n*) echo 'a/a.go:3:6: unreachable func: Old'\n" +
		headExtra + ";;\nesac\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// test:ship-gate-deadcode (D-267): only unreachable funcs that are new against
// the base block; old ones and sealed-interface markers are ignored; a new one
// in a file outside every branch diff still blocks; skipping the gate passes.
func TestShipGateDeadcode(t *testing.T) {
	r := newRepo(t)
	in := r.branch("task/d", "d", map[string]string{"a/d.go": "package a\n\nfunc D() int { return 4 }\n"})
	r.merge(in)
	ctx := context.Background()

	r.g.Config.DeadcodeBin = stubDeadcode(t, "echo 'a/a.go:9:9: unreachable func: x.isMarker'")
	if err := r.g.dead(ctx, in); err != nil {
		t.Errorf("only old and marker funcs: %v\n%s", err, r.out)
	}
	r.g.Config.DeadcodeBin = stubDeadcode(t, "echo 'a/d.go:3:6: unreachable func: D'")
	err := r.g.dead(ctx, in)
	if err == nil || !strings.Contains(err.Error(), "a/d.go: unreachable func: D") {
		t.Errorf("new dead func in the branch diff: err = %v", err)
	}
	r.g.Config.DeadcodeBin = stubDeadcode(t, "echo 'other/z.go:1:1: unreachable func: Z'")
	if err := r.g.dead(ctx, in); err == nil {
		t.Error("a new dead func in a file no branch touched must block")
	}
	in.Skip["deadcode"] = true
	if err := r.g.dead(ctx, in); err != nil {
		t.Errorf("skipped gate blocked: %v", err)
	}
	r.g.Config.DeadcodeBin = ""
	in.Skip["deadcode"] = false
	if err := r.g.dead(ctx, in); err != nil || !strings.Contains(r.out.String(), "WARN") {
		t.Errorf("missing binary must warn only: err=%v", err)
	}
}

type fakeAdvisor struct {
	reply  string
	err    error
	prompt string
}

func (f *fakeAdvisor) Oneshot(_ context.Context, s claude.OneshotSpec) (claude.OneshotResult, error) {
	f.prompt = s.Prompt
	return claude.OneshotResult{Text: f.reply}, f.err
}

// test:ship-gate-advisor (D-267, D-334): the advisor gets a brief with commit
// subjects and the full diff, never truncated; BLOCK fails the gate, PASS passes, and an
// infrastructure error or a missing verdict only warns.
func TestShipGateAdvisor(t *testing.T) {
	r := newRepo(t)
	in := r.branch("task/adv", "add the widget", map[string]string{
		"a/w.go":     "package a\n\nfunc Widget() int { return 5 }\n",
		"a/zhuge.go": "package a\n" + strings.Repeat("// padding line for truncation\n", 1200),
	})
	r.merge(in)
	ctx := context.Background()
	ad := &fakeAdvisor{reply: "FINDING {\"file\":\"a/w.go\",\"symbol\":\"Widget\",\"line\":3,\"rule\":\"1\",\"reason\":\"problem in widget\"}\nVERDICT: BLOCK"}
	r.g.Config.Advisor = ad
	if err := r.g.advise(ctx, in); err == nil || !strings.Contains(err.Error(), "problem in widget") {
		t.Errorf("BLOCK: err = %v", err)
	}
	if !strings.Contains(ad.prompt, "add the widget") || !strings.Contains(ad.prompt, "func Widget()") || strings.Contains(ad.prompt, "truncated") {
		t.Errorf("brief: %d bytes, subject/diff missing or truncated:\n%.300s", len(ad.prompt), ad.prompt)
	}
	ad.reply = "fine\n**VERDICT: PASS**"
	if err := r.g.advise(ctx, in); err != nil {
		t.Errorf("PASS: %v", err)
	}
	ad.reply = "no verdict here"
	if err := r.g.advise(ctx, in); err != nil {
		t.Errorf("no verdict must only warn: %v", err)
	}
	ad.err, ad.reply = os.ErrDeadlineExceeded, ""
	if err := r.g.advise(ctx, in); err != nil {
		t.Errorf("infra failure must only warn: %v", err)
	}
	ad.err, ad.reply = nil, "x\nVERDICT: BLOCK"
	in.Skip["advisor"] = true
	if err := r.g.advise(ctx, in); err != nil {
		t.Errorf("skipped advisor blocked: %v", err)
	}
}

// test:ship-gate-redcheck (D-267): the red-check script runs per branch with the
// merge base and the branch name, and a non-zero exit fails the gate.
func TestShipGateRedcheck(t *testing.T) {
	r := newRepo(t)
	in := r.branch("task/red", "red", map[string]string{"a/r.go": "package a\n\nfunc R() int { return 6 }\n"})
	r.merge(in)
	logf := filepath.Join(t.TempDir(), "args")
	script := filepath.Join(t.TempDir(), "redcheck.sh")
	body := "#!/bin/sh\necho \"$1 $2\" >> " + logf + "\nexit $REDRC\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	r.g.Config.Redcheck = script
	t.Setenv("REDRC", "0")
	if err := r.g.Red(context.Background(), in.Branches[0]); err != nil {
		t.Fatalf("exit 0: %v", err)
	}
	got, _ := os.ReadFile(logf)
	if strings.TrimSpace(string(got)) != in.Base+" task/red" {
		t.Errorf("script args = %q, want %q", got, in.Base+" task/red")
	}
	t.Setenv("REDRC", "1")
	if err := r.g.Red(context.Background(), in.Branches[0]); err == nil {
		t.Error("a failing red check must fail the gate")
	}
}

// test:ship-gate-relevant-tests (D-267): vet and test run for the packages the
// merge changed and for their dependents; a failing dependent test fails.
func TestShipGateRelevantTests(t *testing.T) {
	r := newRepo(t)
	r.write("b/b.go", "package b\n\nimport \"example.com/t/a\"\n\nfunc B() int { return a.A() }\n")
	r.write("b/b_test.go", "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {\n\tif B() != 1 {\n\t\tt.Fatal(\"B changed\")\n\t}\n}\n")
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "add b")
	ok := r.branch("task/ok2", "ok2", map[string]string{"a/a2.go": "package a\n\nfunc A2() int { return 1 }\n"})
	r.merge(ok)
	if err := r.g.relevant(context.Background(), ok); err != nil {
		t.Fatalf("unchanged behaviour: %v\n%s", err, r.out)
	}
	in := r.branch("task/rel", "rel", map[string]string{"a/a.go": "package a\n\nfunc A() int { return 2 }\n"})
	r.merge(in)
	err := r.g.relevant(context.Background(), in)
	if err == nil || !strings.Contains(err.Error(), "example.com/t/b") {
		t.Errorf("dependent package test must fail: %v", err)
	}
}

// test:ship-gate-srt (D-267): every listed sandbox test must PASS; a skipped one
// (no srt on the machine) fails the gate instead of passing silently.
func TestShipGateSrt(t *testing.T) {
	r := newRepo(t)
	r.write("s/s_test.go", "package s\n\nimport \"testing\"\n\nfunc TestRealOne(t *testing.T) {}\n\nfunc TestRealTwo(t *testing.T) { t.Skip(\"no srt\") }\n")
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "s")
	r.g.Config.SRT = SRT{Tests: []string{"TestRealOne"}, Pkgs: []string{"./s"}}
	if err := r.g.srt(context.Background()); err != nil {
		t.Fatalf("passing test: %v", err)
	}
	r.g.Config.SRT.Tests = []string{"TestRealOne", "TestRealTwo"}
	err := r.g.srt(context.Background())
	if err == nil || !strings.Contains(err.Error(), "TestRealTwo") {
		t.Errorf("skipped test: err = %v", err)
	}
	r.g.Config.SRT.Tests = []string{"TestMissing"}
	if err := r.g.srt(context.Background()); err == nil {
		t.Error("a missing test must fail")
	}
}
