package leaks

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

	"github.com/andrewrong/foreman/internal/faillog"
	"github.com/andrewrong/privguard"
)

// The session hooks (D-704) stop a secret or a private value before it is
// committed. They are the early stop only: the gate of the check stage is the
// guarantee, so whatever keeps them from running is said and lets the commit
// through. A session never has the owner's term lists, so they scan with the
// built-in rules.

const (
	// HookFlag starts foreman as a session hook. A program that does not know
	// it (an older foreman, a test binary) exits without doing anything else.
	HookFlag = "-foreman-githook"
	// SessionName is the pinned gitleaks in the session's bin directory, under
	// a name no project tool has.
	SessionName = "foreman-gitleaks"
	// refusedExit is the hook's exit code for findings; any other failure is
	// the environment's.
	refusedExit = 10
)

// InstallHooks writes the hooks of the session repository with git directory
// gitDir, whose default branch is trusted. A fresh clone has no hooks but
// git's samples, so there is none of the project's to keep.
func InstallHooks(gitDir, trusted string) error {
	dir := filepath.Join(gitDir, "hooks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for name, args := range map[string]string{"pre-commit": quote(trusted), "commit-msg": `"$1"`} {
		script := fmt.Sprintf(`#!/bin/sh
# foreman D-704: stop a secret before it is committed.
foreman %s %s %s
s=$?
[ $s -eq 0 ] && exit 0
[ $s -eq %d ] && exit 1
echo "foreman %s: the check could not run (environment, exit $s); nothing was checked, the commit goes on and the check stage's gate decides" >&2
exit 0
`, HookFlag, name, args, refusedExit, name)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o700); err != nil {
			return err
		}
	}
	return nil
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// RunHook is `foreman -foreman-githook pre-commit <default branch>` and
// `... commit-msg <file>`, run by git at the top of the work tree.
func RunHook(ctx context.Context, args []string, stderr io.Writer) int {
	if len(args) != 2 || (args[0] != "pre-commit" && args[0] != "commit-msg") {
		fmt.Fprintln(stderr, "usage: foreman "+HookFlag+" pre-commit <default branch> | commit-msg <file>")
		return 2
	}
	found, err := hookFindings(ctx, args[0], args[1], stderr)
	if err != nil {
		fmt.Fprintf(stderr, "foreman %s: the check could not run (environment): %v; the check stage's gate decides\n", args[0], err)
	}
	if len(found) == 0 {
		return 0
	}
	fmt.Fprintf(stderr, "foreman %s: commit refused, it holds something that must not be committed (the matched text is not shown):\n", args[0])
	hinted := map[string]bool{}
	var hints []string
	for _, f := range found {
		where, _, _ := strings.Cut(f.File, "@")
		if args[0] == "commit-msg" {
			where = "commit message"
		}
		fmt.Fprintf(stderr, "  %s:%d: %s [%s]\n", where, f.Line, f.Kind, f.Rule)
		if h := faillog.WithoutMarkAdvice(privguard.Hint(f.Kind)); h != "" && !hinted[f.Kind] {
			hinted[f.Kind] = true
			hints = append(hints, "  "+f.Kind+": "+h)
		}
	}
	for _, h := range hints {
		fmt.Fprintln(stderr, h)
	}
	fix := "Fix: remove the value (read secrets and local paths from outside the repository at run time), stage the fix and commit again. Do not use --no-verify: the check stage refuses the same content."
	if args[0] == "pre-commit" && slices.ContainsFunc(found, func(f privguard.Finding) bool {
		c, ok := Line(ctx, ".", f)
		return ok && hasMark(c.Text)
	}) {
		// The hook cannot know what the owner approved, so a rewrite of an
		// approved line needs a way through that does not loop (D-709).
		fix = "An allow mark is refused here even on a line the owner has approved. If you are only rewriting a commit that already held this exact line (amend, rebase, or reset and commit again), run git commit --no-verify for that commit: the check stage scans every commit and refuses whatever is not approved. " +
			"For a new marked line, do not bypass: remove the value, or build a fake value at run time; a new mark counts only after the owner has approved it."
	}
	fmt.Fprintln(stderr, fix)
	return refusedExit
}

// hookFindings scans what the pending commit adds (pre-commit) or says
// (commit-msg): it is made as an unreferenced commit and read like any other.
func hookFindings(ctx context.Context, hook, arg string, stderr io.Writer) ([]privguard.Finding, error) {
	git := func(args ...string) (string, error) {
		// git's own environment is kept: it names the index being committed.
		out, err := exec.CommandContext(ctx, "git", args...).Output()
		if err != nil {
			return "", fmt.Errorf("git %s: %w", args[0], err)
		}
		return strings.TrimSpace(string(out)), nil
	}
	tree, message := "HEAD^{tree}", []string{"-F", arg}
	if hook == "pre-commit" {
		var err error
		if tree, err = git("write-tree"); err != nil {
			return nil, err
		}
		message = []string{"-m", "pending"}
	}
	commit := append([]string{"commit-tree", tree, "-p", "HEAD"}, message...)
	// The pending commit alone: what it merges in was committed already.
	exclude := []string{"^HEAD"}
	if merged, err := git("rev-parse", "-q", "--verify", "MERGE_HEAD"); err == nil {
		commit, exclude = append(commit, "-p", merged), append(exclude, "^"+merged)
	}
	head, err := git(commit...)
	if err != nil {
		return nil, err
	}

	var found []privguard.Finding
	gate := privguard.PushGate{BuiltinOnly: true}
	err = gate.Check(ctx, ".", "HEAD", head)
	var refused *privguard.Refusal
	if errors.As(err, &refused) {
		err = nil
		if hook == "pre-commit" { // a marked line of the default branch may move
			var j judge
			if j, err = newJudge(ctx, gate, ".", "HEAD", head, arg); err == nil {
				left, marked := j.sort(refused.Findings)
				refused.Findings = append(left, marked...)
			}
		}
		for _, f := range refused.Findings {
			// An image waits for the owner's approval, which only the gate knows.
			if f.Image == (privguard.ApprovedImage{}) {
				found = append(found, f)
			}
		}
	}
	if err != nil {
		return found, err
	}
	raw, err := Commits(ctx, gate, nil, ".", append([]string{head}, exclude...)...)
	found = append(found, raw...)
	if hook != "pre-commit" || err != nil {
		return found, err
	}
	bin, err := exec.LookPath(SessionName)
	if err != nil {
		fmt.Fprintln(stderr, "foreman pre-commit: gitleaks was not run here (not available in this session); the check stage's gate runs it")
		return found, nil
	}
	leaked, err := Scanner{Argv: []string{bin}}.Scan(ctx, ".", "HEAD", head, arg)
	return append(found, leaked...), err
}
