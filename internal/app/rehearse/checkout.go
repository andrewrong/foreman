package rehearse

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/deploy/toolchain"
	"github.com/andrewrong/foreman/internal/privguard"
)

const cmdTimeout = 15 * time.Minute

// Checkout clones branch of repo into dir (clean tracked tree, no hardlinks so
// nothing written there can reach the source).
func Checkout(ctx context.Context, repo, branch, dir string) error {
	c := exec.CommandContext(ctx, "git", "clone", "--quiet", "--local", "--no-hardlinks", "--branch", branch, repo, dir)
	c.Env = append(os.Environ(), privguard.ScrubbedGitEnv()...)
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("checkout %s: %v: %s", branch, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func hasMise(dir string) bool {
	for _, n := range []string{"mise.toml", ".mise.toml", ".tool-versions"} {
		if _, err := os.Stat(filepath.Join(dir, n)); err == nil {
			return true
		}
	}
	return false
}

// run executes one shell line in dir: through mise when the checkout pins
// tools, on the plain PATH otherwise (the same environment the pipeline uses).
func run(ctx context.Context, dir, line string, environ []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, cmdTimeout) // real-clock: bounds a child process, not scheduled work
	defer cancel()
	args := []string{"-c", line}
	name := "/bin/sh"
	env := environ
	if hasMise(dir) {
		empty := filepath.Join(os.TempDir(), "rehearse-empty-mise.toml")
		_ = os.WriteFile(empty, nil, 0o600)
		name, args = "mise", append([]string{"exec", "--", "/bin/sh"}, args...)
		env = append(toolchain.Env(environ), "MISE_TRUSTED_CONFIG_PATHS="+dir, "MISE_YES=1", "MISE_GLOBAL_CONFIG_FILE="+empty)
	}
	c := exec.CommandContext(ctx, name, args...)
	c.Dir, c.Env = dir, env
	out, err := c.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// DryRun runs the L0 commands and the [[ci]] l0 rows in a clean checkout. A
// failing command fails the stage; no command at all fails it too.
func DryRun(ctx context.Context, dir string, cmds []string, environ []string) Step {
	st := Step{Stage: StageDryRun, Name: "L0 命令在干净检出上运行", Class: ClassProject}
	if len(cmds) == 0 {
		st.Detail = "没有任何 L0 命令可演练"
		return st
	}
	for _, c := range cmds {
		if out, err := run(ctx, dir, c, environ); err != nil {
			if len(out) > 600 {
				out = out[len(out)-600:]
			}
			st.Detail = fmt.Sprintf("命令失败：%s\n%v\n%s", c, err, out)
			return st
		}
	}
	st.OK = true
	return st
}
