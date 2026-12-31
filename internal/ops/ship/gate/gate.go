// Package gate implements the local quality gates of foreman ship (D-267): the
// fast checks that must pass before CI starts, and the slow ones that run beside
// CI. Every check runs real tools in the repository directory.
package gate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/ops"
	"github.com/andrewrong/foreman/internal/ops/cpubudget"
	"github.com/andrewrong/foreman/internal/ops/ship"
	"github.com/andrewrong/foreman/internal/shorttmp"
)

// Advisor is the model consult the advisor review uses (harness Oneshot).
type Advisor interface {
	Oneshot(ctx context.Context, s claude.OneshotSpec) (claude.OneshotResult, error)
}

// SRT names the real-sandbox tests that must PASS on this machine.
type SRT struct {
	Tests []string
	Pkgs  []string
	Env   []string
}

// Config configures a Gate. An empty Redcheck, DeadcodeBin or Advisor, or an
// SRT without tests, switches that check off with a printed warning.
type Config struct {
	Dir          string   // repository (the merged tree)
	Env          []string // extra environment for every command
	Out          io.Writer
	Redcheck     string // test-first script: <merge-base> <branch>
	DeadcodeBin  string
	Advisor      Advisor
	AdvisorModel string
	// AdvisorBatchBytes is the diff bytes per advisor call; 0 means
	// defaultBatchBytes (D-334).
	AdvisorBatchBytes int
	SRT               SRT
	// TmpRoot is runtime.toml tmp_root (D-499): the directory the gate's
	// scratch dirs live in, so go builds do not write to the system disk.
	// Empty means the system temp dir and an untouched environment.
	TmpRoot string
	// CPU is the shared CPU budget (D-604) every go command and the dead-code
	// and red-check tools run through; nil runs them unbudgeted.
	CPU *cpubudget.Budget
}

// Gate implements ship.Gates.
type Gate struct{ Config }

// SetDir points the gate at another checkout: the private worktree a ship works in.
func (g *Gate) SetDir(dir string) { g.Dir = dir }

// New returns a Gate.
func New(c Config) *Gate {
	if c.Out == nil {
		c.Out = io.Discard
	}
	return &Gate{c}
}

// tmpRoot is the configured temp root when it is a directory now, else "": an
// unmounted RAM disk must not fail a ship (D-529).
func (g *Gate) tmpRoot() string {
	if fi, err := os.Stat(g.TmpRoot); err != nil || !fi.IsDir() {
		return ""
	}
	return g.TmpRoot
}

func (g *Gate) say(format string, a ...any) { fmt.Fprintf(g.Out, format+"\n", a...) }

// sh runs a command in dir and returns its combined output.
func (g *Gate) sh(ctx context.Context, dir string, env []string, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), g.Env...), env...)
	if g.tmpRoot() != "" {
		// A per-command dir under the root; TMPDIR and GOTMPDIR come last so
		// they win over anything inherited (D-499). FOREMAN_TMP_ROOT makes the
		// project's own short-path test directories follow (D-529).
		tmp, err := os.MkdirTemp(g.tmpRoot(), "fg.")
		if err != nil {
			return "", err
		}
		defer func() {
			if err := shorttmp.RemoveAll(tmp); err != nil { // D-601: read-only module trees; say so
				g.say("warning: gate scratch %s not removed: %v", tmp, err)
			}
		}()
		cmd.Env = append(cmd.Env, "TMPDIR="+tmp, "GOTMPDIR="+tmp, "FOREMAN_TMP_ROOT="+g.tmpRoot())
	}
	if job := g.budget(ctx, cmd, name); job != nil {
		defer job.Done()
	}
	defer shorttmp.ShareGoCache(cmd)() // D-599: the cache is in use while the command lives
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// budget fits a go command (weighed by its packages and recorded times) or a
// heavy tool to the CPU budget; other commands are cheap and left alone. GOMAXPROCS
// is dropped from the environment so the granted slots decide it. A canceled ctx
// leaves the command to fail on its own.
func (g *Gate) budget(ctx context.Context, cmd *exec.Cmd, name string) *cpubudget.Job {
	if g.CPU == nil {
		return nil
	}
	w := cpubudget.Auto
	switch {
	case name == "go":
	case name != "" && (name == g.DeadcodeBin || name == g.Redcheck):
		w = cpubudget.Medium
	default:
		return nil
	}
	cmd.Env = slices.DeleteFunc(cmd.Env, func(kv string) bool { return strings.HasPrefix(kv, "GOMAXPROCS=") })
	job, err := g.CPU.Prepare(ctx, cmd, w)
	if err != nil {
		return nil
	}
	return job
}

func (g *Gate) git(ctx context.Context, args ...string) (string, error) {
	args = ops.SeeAll(args)
	if len(args) > 0 && args[0] == "diff" {
		// Attributes from the empty tree: what a diff shows is decided by content (D-701).
		args = append([]string{"--attr-source=4b825dc642cb6eb9a060e54bf8d69288fbee4904"}, args...)
	}
	return g.sh(ctx, g.Dir, []string{"GIT_NO_REPLACE_OBJECTS=1"}, "git", args...) // D-721
}

// step runs one named command and wraps a failure with the step name and output.
func (g *Gate) step(ctx context.Context, name string, env []string, cmd string, args ...string) error {
	out, err := g.sh(ctx, g.Dir, env, cmd, args...)
	if err != nil {
		return fmt.Errorf("%s: %w\n%s", name, err, strings.TrimSpace(out))
	}
	return nil
}

func (g *Gate) exists(rel string) bool {
	_, err := os.Stat(filepath.Join(g.Dir, rel))
	return err == nil
}

// privacyPattern finds local paths and real addresses in tracked files (C-09).
// It is assembled so this file does not match itself.
const privacyPattern = "/Us" + "ers/|/Vol" + "umes/|/private/" + "tmp|@gm" + "ail"

func privacyExcludes() []string {
	return []string{":!spec/design/privguard.yaml", ":!AGENTS.md", ":!.pre-commit-config.yaml", ":!tools/hooks/prepush-scan.sh"}
}

// Fast runs the checks that take seconds to a minute: formatting of tracked Go
// files, build, vet (which also compiles every test), the generated test index,
// and the privacy scan.
func (g *Gate) Fast(ctx context.Context, _ ship.GateInput) error {
	tracked, err := g.git(ctx, "ls-files", "*.go")
	if err != nil {
		return fmt.Errorf("git ls-files: %w", err)
	}
	if files := strings.Fields(tracked); len(files) > 0 {
		out, err := g.sh(ctx, g.Dir, nil, "gofmt", append([]string{"-l"}, files...)...)
		if err != nil || strings.TrimSpace(out) != "" {
			return fmt.Errorf("gofmt: unformatted or unparsable files:\n%s", strings.TrimSpace(out))
		}
	}
	if err := g.step(ctx, "go build", nil, "go", "build", "./..."); err != nil {
		return err
	}
	if err := g.step(ctx, "go vet", []string{"GOMAXPROCS=2"}, "go", "vet", "./..."); err != nil {
		return err
	}
	if g.exists("tools/testtrace.rb") {
		out, err := g.sh(ctx, g.Dir, nil, "sh", "-c", "ruby tools/testtrace.rb </dev/null")
		if err != nil || !strings.Contains(out, "uncovered=0") {
			return fmt.Errorf("testtrace: spec items without tests:\n%s", lastLines(out, 5))
		}
	}
	if g.exists("internal/spec/lint") {
		if err := g.step(ctx, "tests.yaml freshness", []string{"GOMAXPROCS=2"}, "go", "test", "-count=1", "-run", "^TestTestsYamlFresh$", "./internal/spec/lint"); err != nil {
			return err
		}
	}
	out, err := g.git(ctx, append([]string{"grep", "-nE", privacyPattern, "--", "."}, privacyExcludes()...)...)
	if err == nil {
		return fmt.Errorf("privacy: local path or address in tracked files:\n%s", strings.TrimSpace(out))
	}
	return nil
}

// Slow runs the checks that take minutes and reports every failure at once
// (D-330): the quality gates (size report, dead code, advisor review, the last running beside the
// others) and the real-sandbox tests. The relevant-package vet and test re-run
// is gone (D-604): CI runs the full suite.
func (g *Gate) Slow(ctx context.Context, in ship.GateInput) error {
	q := g.quality(ctx, in)
	srt := g.srt(ctx)
	g.verdict("srt", srt, len(g.SRT.Tests) == 0)
	return errors.Join(q, srt)
}

// verdict prints one line per sub-gate of the slow gate (D-519): PASS, FAIL, or
// SKIP when the gate was switched off or has nothing configured to run.
func (g *Gate) verdict(name string, err error, skipped bool) {
	word := "PASS"
	switch {
	case skipped:
		word = "SKIP"
	case err != nil:
		word = "FAIL"
	}
	g.say("gate %s: %s", name, word)
}

func lastLines(s string, n int) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	if len(l) > n {
		l = l[len(l)-n:]
	}
	return strings.Join(l, "\n")
}

// Red runs the test-first script for one branch: its new tests must fail on the
// code before the branch (merge base). It runs before the branch is merged.
func (g *Gate) Red(ctx context.Context, b ship.Branch) error {
	if g.Redcheck == "" {
		g.say("WARN: no red-check script configured; test-first check skipped")
		return nil
	}
	out, err := g.sh(ctx, g.Dir, nil, g.Redcheck, b.MergeBase, b.Name)
	g.say("%s", strings.TrimSpace(out))
	if err != nil {
		return fmt.Errorf("red check failed for %s", b.Name)
	}
	return nil
}
