package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/keeper/deploy/toolchain"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// draftAcc is the tool environment `foreman draft check` runs acceptance
// commands in (D-420): a clean checkout of the project's base branch, the
// commands started through `mise exec --` with the keeper's toolchain variables
// stripped (D-417). Its fields are the seams tests replace.
type draftAcc struct {
	Environ  func() []string
	LookMise func() (string, error)
	Checkout func(ctx context.Context, repo, branch string) (dir string, cleanup func(), err error)
	Exec     func(ctx context.Context, dir string, env, argv []string) (out string, exit int, err error)
}

// accTimeout bounds one acceptance command; the command line has no stage
// deadline of its own.
const accTimeout = 15 * time.Minute

func defaultDraftAcc() draftAcc {
	return draftAcc{
		Environ:  os.Environ,
		LookMise: func() (string, error) { return exec.LookPath("mise") },
		Checkout: gitCheckout,
		Exec: func(ctx context.Context, dir string, env, argv []string) (string, int, error) {
			ctx, cancel := context.WithTimeout(ctx, accTimeout) // real-clock: bounds a child process
			defer cancel()
			var buf bytes.Buffer
			c := exec.CommandContext(ctx, argv[0], argv[1:]...)
			c.Dir, c.Env, c.Stdout, c.Stderr = dir, env, &buf, &buf
			err := c.Run()
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				return buf.String(), ee.ExitCode(), nil
			}
			return buf.String(), 0, err
		},
	}
}

// gitCheckout clones the committed state of branch of the repository at repo
// into a fresh directory, so no ignored or untracked file of the live project
// directory is in it.
func gitCheckout(ctx context.Context, repo, branch string) (string, func(), error) {
	dir, err := os.MkdirTemp("", "foreman-draft-check-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	var buf bytes.Buffer
	c := exec.CommandContext(ctx, "git", "clone", "--quiet", "--local", "--no-hardlinks", "--branch", branch, "--", repo, dir)
	c.Stdout, c.Stderr = &buf, &buf
	if err := c.Run(); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("git clone of branch %s of %s: %v: %s", branch, repo, err, strings.TrimSpace(buf.String()))
	}
	return dir, cleanup, nil
}

// baseBranch is the branch acceptance commands are judged on: where merges go.
func baseBranch(p schema.Project) string {
	for _, b := range []string{p.TargetBranch, p.DefaultBranch} {
		if b != "" {
			return b
		}
	}
	return "main"
}

// hasMiseConfig reports whether the checkout declares its tools.
func hasMiseConfig(dir string) bool {
	for _, f := range []string{"mise.toml", ".mise.toml", ".tool-versions"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			return true
		}
	}
	return false
}

// accTail is how many trailing output lines of a failed item are shown.
const accTail = 10

// accHint is the Chinese hint shown with a failure on the base branch.
const accHint = "提示：验收命令在基线分支上失败是正常的（需求的改动还没做）。但如果失败与所提需求无关（例如干净检出上的编译错误、缺文件），说明验收命令缺少准备步骤（生成文件、安装依赖等）；请把准备步骤写进命令，例如 `bash scripts/xxx.sh && go test ./...`。"

// checkAcceptance runs the draft's command items on a clean checkout of the
// project's base branch and writes what it found to w (D-420). A failure on the
// base branch is shown, not an error: the change is not made yet. It returns
// false only when the tool environment could not be built (nothing ran).
func (a draftAcc) checkAcceptance(ctx context.Context, w io.Writer, file string, d model.Draft, p schema.Project) bool {
	var items []model.Acceptance
	for _, o := range d.Spec.Outcome {
		if o.Verify == model.VerifyCommand {
			items = append(items, o)
		}
	}
	if len(items) == 0 {
		return true
	}
	unrunnable := func(why string) bool {
		fmt.Fprintf(w, "%s: acceptance: could not run: %s\n  hint: 检查环境无法建立，验收命令没有运行；修好上述问题后重新运行 foreman draft check\n", file, why)
		return false
	}
	mise, err := a.LookMise()
	if err != nil {
		return unrunnable("mise is not available (" + err.Error() + ")")
	}
	dir, cleanup, err := a.Checkout(ctx, p.RepoPath, baseBranch(p))
	if err != nil {
		return unrunnable("no clean checkout of the base branch (" + firstLine(err.Error()) + ")")
	}
	defer cleanup()
	if !hasMiseConfig(dir) {
		return unrunnable("the base branch has no mise.toml, so the tools the commands need cannot be resolved (add mise.toml declaring them, for example go)")
	}
	env := append(toolchain.Env(a.Environ()), "MISE_TRUSTED_CONFIG_PATHS="+dir, "MISE_YES=1")
	for _, it := range items {
		out, exit, err := a.Exec(ctx, dir, env, []string{mise, "exec", "--", "/bin/sh", "-c", it.VerifyDetail})
		switch {
		case err != nil:
			return unrunnable("item " + it.ID + " could not be started (" + firstLine(err.Error()) + ")")
		case exit == 0:
			fmt.Fprintf(w, "%s: acceptance %s: passes on the base branch\n", file, it.ID)
		default:
			fmt.Fprintf(w, "%s: acceptance %s: fails on the base branch (exit %d); last lines of its output:\n", file, it.ID, exit)
			for _, l := range lastLines(out, accTail) {
				fmt.Fprintf(w, "    | %s\n", l)
			}
			fmt.Fprintf(w, "  %s\n", accHint)
		}
	}
	return true
}

// run runs the draft's acceptance commands (D-420). Without a
// loaded project setup or a project for the req_id there is no repository to
// check out: the check says it was skipped and why, and does not fail. False:
// the tool environment could not be built, so the check fails.
func (a draftAcc) run(ctx context.Context, w io.Writer, file string, d model.Draft, eff *schema.Effective, home string) bool {
	hasCmd := false
	for _, o := range d.Spec.Outcome {
		hasCmd = hasCmd || o.Verify == model.VerifyCommand
	}
	if !hasCmd {
		return true
	}
	why := ""
	switch {
	case home == "":
		why = "FOREMAN_HOME is not set"
	case eff == nil:
		why = "the project setup is unreadable"
	}
	var p schema.Project
	if why == "" {
		var ok bool
		if p, ok = projectOf(d.ReqID, eff); !ok {
			why = "no project matches req_id " + d.ReqID
		}
	}
	if why != "" {
		fmt.Fprintf(w, "%s: skipped: acceptance commands were not run (%s); no repository to check out\n", file, why)
		return true
	}
	return a.checkAcceptance(ctx, w, file, d, p)
}

// lastLines is the last n non-empty-trailing lines of s.
func lastLines(s string, n int) []string {
	lines := strings.Split(strings.TrimRight(s, "\r\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}
