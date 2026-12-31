// Package leaks runs the secret scanner of the projects' CI, gitleaks, over
// what a change adds (D-704). The privacy gate and the session hooks use it.
package leaks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/andrewrong/privguard"
)

// Version is the scanner the projects' CI runs (D-704).
const Version = "8.30.1"

// gitleaksFound is the exit code asked of gitleaks for findings, so that its
// own failures (exit 1) are never read as a result.
const gitleaksFound = 77

// Scanner runs gitleaks the way a project's CI does (D-704). The zero value is
// the pinned scanner; Argv replaces the program in tests.
type Scanner struct {
	Argv []string
	// Clean, when set, holds the ranges already scanned without a finding. The
	// pipeline asks again for one range many times (a wait for CI repeats it),
	// and the answer is fixed by the commits, the default branch and the scanner.
	Clean *sync.Map
}

func (l Scanner) argv(ctx context.Context) []string {
	if len(l.Argv) > 0 {
		return l.Argv
	}
	if bin, err := Binary(ctx); err == nil {
		return []string{bin}
	}
	return []string{"mise", "x", "gitleaks@" + Version, "--", "gitleaks"}
}

// Binary is the installed gitleaks of Version: the one on PATH, else mise's.
// It installs nothing.
func Binary(ctx context.Context) (string, error) {
	// A mise shim resolves to mise itself, which is not the program to run.
	if bin, err := exec.LookPath("gitleaks"); err == nil {
		if real, err := filepath.EvalSymlinks(bin); err == nil && filepath.Base(real) == "gitleaks" && runsVersion(ctx, real) {
			return real, nil
		}
	}
	out, err := exec.CommandContext(ctx, "mise", "where", "gitleaks@"+Version).Output()
	if err != nil {
		return "", fmt.Errorf("gitleaks %s is not on PATH and mise has no installed copy (mise where: %w)", Version, err)
	}
	bin := filepath.Join(strings.TrimSpace(string(out)), "gitleaks")
	if !runsVersion(ctx, bin) {
		return "", fmt.Errorf("%s does not run as gitleaks %s", bin, Version)
	}
	return bin, nil
}

func runsVersion(ctx context.Context, bin string) bool {
	out, err := exec.CommandContext(ctx, bin, "version").Output()
	return err == nil && strings.TrimSpace(string(out)) == Version
}

type leak struct {
	RuleID, File, Commit string
	StartLine            int
}

type leakScan struct {
	ctx             context.Context
	argv, env       []string
	gitDir, scratch string
}

// Scan returns what gitleaks finds in what base..head adds: every commit of the
// range on its own, as CI scans it, and the net change as the one commit that
// lasts, which also covers what only a merge commit holds. trusted is the
// default branch: its config and ignore file are used, never the scanned
// commits' own, and lines it already has are not new. "" means base. Every way
// of not getting a result is an error.
func (l Scanner) Scan(ctx context.Context, dir, base, head, trusted string) ([]privguard.Finding, error) {
	scratch, err := os.MkdirTemp("", "fm-leaks")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(scratch)
	s := leakScan{ctx: ctx, scratch: scratch, env: slices.DeleteFunc(privguard.ScrubbedGitEnv(), func(kv string) bool { return strings.HasPrefix(kv, "GITLEAKS_") })}
	if s.gitDir, err = s.git(dir, "rev-parse", "--absolute-git-dir"); err != nil {
		return nil, err
	}
	exclude := "^" + base
	if trusted == "" {
		trusted = base
	} else {
		exclude += " ^" + trusted
		// The default branch as of the change, not as it has moved since.
		if trusted, err = s.git(s.gitDir, "merge-base", head, trusted); err != nil {
			return nil, err
		}
	}
	ids, err := s.git(s.gitDir, "rev-parse", base, head, trusted)
	if err != nil {
		return nil, err
	}
	key := strings.Join(l.Argv, " ") + "\n" + ids
	if l.Clean != nil {
		if _, ok := l.Clean.Load(key); ok {
			return nil, nil
		}
	}
	s.argv = l.argv(ctx)
	s.env = append(s.env, "GIT_ATTR_SOURCE="+trusted, "GIT_AUTHOR_NAME=gate", "GIT_AUTHOR_EMAIL=gate@invalid",
		"GIT_COMMITTER_NAME=gate", "GIT_COMMITTER_EMAIL=gate@invalid")
	if err := s.config(trusted); err != nil {
		return nil, err
	}
	each, err := s.run(head + " " + exclude)
	if err != nil {
		return nil, err
	}
	net, err := s.git(s.gitDir, "commit-tree", head+"^{tree}", "-p", base, "-m", "gate")
	if err != nil {
		return nil, err
	}
	whole, err := s.run("-1 " + net)
	if err != nil {
		return nil, err
	}
	var out []privguard.Finding
	seen := map[string]bool{}
	add := func(f leak, commit string) {
		out = append(out, privguard.Finding{Rule: "gitleaks", Kind: f.RuleID, File: f.File + "@" + commit[:min(8, len(commit))], Line: f.StartLine})
		seen[fmt.Sprint(f.RuleID, f.File, f.StartLine)] = true
	}
	for _, f := range each {
		add(f, f.Commit)
	}
	for _, f := range whole {
		if !seen[fmt.Sprint(f.RuleID, f.File, f.StartLine)] && !s.known(trusted, head, f) {
			add(f, head)
		}
	}
	if len(out) == 0 && l.Clean != nil {
		l.Clean.Store(key, true)
	}
	return out, nil
}

// known reports whether the found line is already in the file on trusted.
func (s leakScan) known(trusted, head string, f leak) bool {
	now, err := s.git(s.gitDir, "show", head+":"+f.File)
	lines := strings.Split(now, "\n")
	if err != nil || f.StartLine < 1 || f.StartLine > len(lines) {
		return false
	}
	before, err := s.git(s.gitDir, "show", trusted+":"+f.File)
	return err == nil && slices.Contains(strings.Split(before, "\n"), lines[f.StartLine-1])
}

// config writes the config and ignore file of rev beside the scan.
func (s leakScan) config(rev string) error {
	for name, fallback := range map[string]string{".gitleaks.toml": "[extend]\nuseDefault = true\n", ".gitleaksignore": ""} {
		body := fallback
		have, err := s.git(s.gitDir, "ls-tree", "--name-only", rev, "--", name)
		if err != nil {
			return err
		}
		if have != "" {
			if body, err = s.git(s.gitDir, "show", rev+":"+name); err != nil {
				return err
			}
		}
		if err := os.WriteFile(filepath.Join(s.scratch, name), []byte(body+"\n"), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func (s leakScan) git(dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(s.ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = s.env
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("gitleaks gate: git %s: %w", args[0], err)
	}
	return strings.TrimSpace(string(out)), nil
}

// run scans the commits logOpts selects. The source is the git directory, so
// that no file of a working tree is read as scan config.
func (s leakScan) run(logOpts string) ([]leak, error) {
	report := filepath.Join(s.scratch, "report.json")
	_ = os.Remove(report)
	args := append(slices.Clone(s.argv[1:]), "git", "--no-banner", "--no-color", "--redact", "--log-level", "error",
		"--exit-code", fmt.Sprint(gitleaksFound), "--report-format", "json", "--report-path", report,
		"--config", filepath.Join(s.scratch, ".gitleaks.toml"),
		"--gitleaks-ignore-path", filepath.Join(s.scratch, ".gitleaksignore"), "--log-opts", logOpts, s.gitDir)
	cmd := exec.CommandContext(s.ctx, s.argv[0], args...)
	cmd.Dir, cmd.Env, cmd.WaitDelay = s.scratch, s.env, 5*time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != gitleaksFound) {
		return nil, unscanned("%v: %s", err, stderr.String())
	}
	// A git failure inside gitleaks is only logged; the exit code says clean.
	if strings.Contains(stderr.String(), " ERR ") {
		return nil, unscanned("partial scan: %s", stderr.String())
	}
	raw, rerr := os.ReadFile(report)
	var found []leak
	if rerr == nil {
		rerr = json.Unmarshal(raw, &found)
	}
	if rerr != nil || (err != nil) != (len(found) > 0) {
		return nil, unscanned("no usable report")
	}
	return found, nil
}

func unscanned(format string, a ...any) error {
	msg := fmt.Sprintf(format, a...)
	return fmt.Errorf("gitleaks %s gate could not run, nothing passed: %s", Version, privguard.Redact(msg[max(0, len(msg)-500):]))
}
