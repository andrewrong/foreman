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
	"slices"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/keeper/deploy/toolchain"
	"github.com/andrewrong/foreman/internal/spec/model"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// draftAcc is the tool environment `foreman draft check` runs acceptance
// commands in (D-420): a clean checkout of the project's base branch, the
// commands started through `mise exec --` with the keeper's toolchain variables
// stripped (D-417). Its fields are the seams tests replace.
type draftAcc struct {
	Environ  func() []string
	LookMise func() (string, error)
	Checkout func(ctx context.Context, sources []string, branch string) (dir string, cleanup func(), err error)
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

// gitCheckout makes a fresh directory holding the committed base branch of the
// first of sources that has it, so no ignored or untracked file of the live
// project directory is in it. The sources are foremand's mirror (kept current
// from the remote, what the pipeline runs on) and then the project's working
// copy (D-424).
func gitCheckout(ctx context.Context, sources []string, branch string) (string, func(), error) {
	var errs []string
	for _, src := range sources {
		dir, err := os.MkdirTemp("", "foreman-draft-check-")
		if err != nil {
			return "", nil, err
		}
		cleanup := func() { _ = os.RemoveAll(dir) }
		if err := cloneBase(ctx, src, dir, branch); err != nil {
			cleanup()
			errs = append(errs, fmt.Sprintf("git checkout of branch %s of %s: %v", branch, src, err))
			continue
		}
		return dir, cleanup, nil
	}
	return "", nil, errors.New(strings.Join(errs, "; "))
}

// cloneBase clones src into dir and checks out the base: the remote-tracking
// refs/remotes/origin/<branch> of src when it has one (what its last fetch
// brought; the owner's local branch is usually behind it, D-424), else its
// branch.
func cloneBase(ctx context.Context, src, dir, branch string) error {
	if err := gitRun(ctx, "", "clone", "--quiet", "--local", "--no-hardlinks", "--no-checkout", "--", src, dir); err != nil {
		return err
	}
	ref := "refs/remotes/origin/" + branch // in the clone: src's own branch
	if gitRun(ctx, src, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+branch+"^{commit}") == nil {
		ref = "refs/foreman/base"
		if err := gitRun(ctx, dir, "fetch", "--quiet", "--no-tags", src, "refs/remotes/origin/"+branch+":"+ref); err != nil {
			return err
		}
	}
	return gitRun(ctx, dir, "checkout", "--quiet", "--detach", ref)
}

// gitRun runs git in dir (the current directory when empty); a failure carries
// git's own output.
func gitRun(ctx context.Context, dir string, args ...string) error {
	var buf bytes.Buffer
	c := exec.CommandContext(ctx, "git", args...)
	c.Dir, c.Stdout, c.Stderr = dir, &buf, &buf
	if err := c.Run(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(buf.String()))
	}
	return nil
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
func (a draftAcc) checkAcceptance(ctx context.Context, w io.Writer, file string, d model.Draft, p schema.Project, sources []string) bool {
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
	dir, cleanup, err := a.Checkout(ctx, sources, baseBranch(p))
	if err != nil {
		return unrunnable("no clean checkout of the base branch (" + firstLine(err.Error()) + ")")
	}
	defer cleanup()
	env := toolchain.Env(a.Environ())
	prefix := []string{}
	if hasMiseConfig(dir) {
		mise, err := a.LookMise()
		if err != nil {
			return unrunnable("mise is not available (" + err.Error() + ")")
		}
		// Tools come from the repo's mise.toml only: an empty file stands in for
		// the owner's global mise settings, whose tools (not installed where the
		// check runs, or not writable there) would otherwise be installed first.
		noGlobal := filepath.Join(dir, ".foreman-no-global.toml")
		if err := os.WriteFile(noGlobal, nil, 0o600); err != nil {
			return unrunnable("cannot prepare the tool environment (" + firstLine(err.Error()) + ")")
		}
		env = append(env, "MISE_TRUSTED_CONFIG_PATHS="+dir, "MISE_YES=1", "MISE_GLOBAL_CONFIG_FILE="+noGlobal)
		prefix = []string{mise, "exec", "--"}
	} else {
		fmt.Fprintf(w, "%s: acceptance: the base branch has no mise.toml; running the commands on the plain PATH (declare the tools in mise.toml to pin them)\n", file)
	}
	if why := a.prepare(ctx, dir, env, prefix, p); why != "" {
		return unrunnable(why)
	}
	for _, it := range items {
		out, exit, err := a.Exec(ctx, dir, env, append(slices.Clone(prefix), "/bin/sh", "-c", it.VerifyDetail))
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

// prepare runs the install steps the acceptance stage runs before an
// acceptance command (D-322), planned by the same code, in the checkout: without
// them a command that needs installed dependencies fails on a clean checkout for
// a reason that is not the draft's (D-424). It returns why the environment could
// not be prepared, or "".
func (a draftAcc) prepare(ctx context.Context, dir string, env, prefix []string, p schema.Project) string {
	profiles, err := schema.LoadEmbedded()
	if err != nil {
		return "cannot read the language profiles (" + firstLine(err.Error()) + ")"
	}
	steps, err := stagecheck.PrepareSteps(ctx, dir, profiles, schema.ProfileOverrides(p))
	if err != nil {
		return "cannot plan the preparation (" + firstLine(err.Error()) + ")"
	}
	for _, st := range steps {
		cmd := strings.Join(st.Argv, " ")
		out, exit, err := a.Exec(ctx, filepath.Join(dir, st.Dir), env, append(slices.Clone(prefix), st.Argv...))
		switch {
		case err != nil:
			return "preparation step `" + cmd + "` in " + st.Dir + " could not be started (" + firstLine(err.Error()) + ")"
		case exit != 0:
			return fmt.Sprintf("preparation step `%s` in %s failed (exit %d): %s", cmd, st.Dir, exit, strings.Join(lastLines(out, accTail), " | "))
		}
	}
	return ""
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
	name := ""
	if why == "" {
		var ok bool
		if name, p, ok = projectNamed(d.ReqID, eff); !ok {
			why = "no project matches req_id " + d.ReqID
		}
	}
	if why != "" {
		fmt.Fprintf(w, "%s: skipped: acceptance commands were not run (%s); no repository to check out\n", file, why)
		return true
	}
	return a.checkAcceptance(ctx, w, file, d, p, []string{session.MirrorDir(home, name), p.RepoPath})
}

// lastLines is the last n non-empty-trailing lines of s.
func lastLines(s string, n int) []string {
	lines := strings.Split(strings.TrimRight(s, "\r\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}
