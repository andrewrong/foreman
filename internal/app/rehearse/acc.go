package rehearse

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/keeper/deploy/toolchain"
	"github.com/andrewrong/foreman/internal/shorttmp"
	"github.com/andrewrong/foreman/internal/spec/model"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// Acc is the tool environment outside the sandbox that `foreman draft check`
// (D-420) and the onboarding rehearsal (D-425) share: a clean checkout of the
// project's base branch, commands started through `mise exec --` with the
// keeper's toolchain variables stripped (D-417), and the install steps of the
// acceptance stage run first (D-424). Its fields are the seams tests replace;
// a nil field takes the real implementation.
type Acc struct {
	Environ  func() []string
	LookMise func() (string, error)
	Checkout func(ctx context.Context, sources []string, branch string) (dir string, cleanup func(), err error)
	Exec     func(ctx context.Context, dir string, env, argv []string) (out string, exit int, err error)
}

// execTimeout bounds one command; the callers have no stage deadline.
const execTimeout = 15 * time.Minute

// DefaultAcc is the real environment.
func DefaultAcc() Acc {
	return Acc{
		Environ:  os.Environ,
		LookMise: func() (string, error) { return exec.LookPath("mise") },
		Checkout: GitCheckout,
		Exec: func(ctx context.Context, dir string, env, argv []string) (string, int, error) {
			ctx, cancel := context.WithTimeout(ctx, execTimeout) // real-clock: bounds a child process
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

// Filled returns a with every nil field set to the real implementation.
func (a Acc) Filled() Acc {
	d := DefaultAcc()
	if a.Environ == nil {
		a.Environ = d.Environ
	}
	if a.LookMise == nil {
		a.LookMise = d.LookMise
	}
	if a.Checkout == nil {
		a.Checkout = d.Checkout
	}
	if a.Exec == nil {
		a.Exec = d.Exec
	}
	return a
}

// GitCheckout makes a fresh directory holding the committed base branch of the
// first of sources that has it, so no ignored or untracked file of the live
// project directory is in it. The sources are foremand's mirror (kept current
// from the remote, what the pipeline runs on) and then the project's working
// copy (D-424).
func GitCheckout(ctx context.Context, sources []string, branch string) (string, func(), error) {
	var errs []string
	for _, src := range sources {
		dir, err := os.MkdirTemp(shorttmp.ScratchRoot(), "foreman-checkout-")
		if err != nil {
			return "", nil, err
		}
		release := shorttmp.HoldDir(dir) // D-629: no sweep between two commands
		cleanup := func() {              // D-601: read-only module trees; a failure is reported, not dropped
			release()
			if err := shorttmp.RemoveAll(dir); err != nil {
				fmt.Fprintf(os.Stderr, "warning: checkout %s not removed: %v\n", dir, err)
			}
		}
		if err := CloneBase(ctx, src, dir, branch); err != nil {
			cleanup()
			errs = append(errs, fmt.Sprintf("git checkout of branch %s of %s: %v", branch, src, err))
			continue
		}
		return dir, cleanup, nil
	}
	return "", nil, errors.New(strings.Join(errs, "; "))
}

// CloneBase clones src into dir and checks out the base: the remote-tracking
// refs/remotes/origin/<branch> of src when it has one (what its last fetch
// brought; the owner's local branch is usually behind it, D-424), else its
// branch.
func CloneBase(ctx context.Context, src, dir, branch string) error {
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

// BaseBranch is the branch commands are judged on: where merges go.
func BaseBranch(p schema.Project) string {
	for _, b := range []string{p.TargetBranch, p.DefaultBranch} {
		if b != "" {
			return b
		}
	}
	return "main"
}

// ConfigHash identifies the configuration of a project that a rehearsal judged:
// everything but the admission table, whose rectify date moves on its own.
func ConfigHash(p schema.Project) string {
	p.Admission = schema.Admission{}
	b, _ := json.Marshal(p)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// HasMiseConfig reports whether the checkout declares its tools.
func HasMiseConfig(dir string) bool {
	for _, f := range []string{"mise.toml", ".mise.toml", ".tool-versions"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			return true
		}
	}
	return false
}

// Tools builds the environment commands run in on checkout dir: the keeper's
// toolchain variables stripped and, when the checkout declares tools, the
// `mise exec --` prefix. plain is true when there is no mise config (the
// commands then run on the plain PATH).
func (a Acc) Tools(dir string) (env, prefix []string, plain bool, err error) {
	env = toolchain.Env(a.Environ())
	if !HasMiseConfig(dir) {
		return env, []string{}, true, nil
	}
	mise, err := a.LookMise()
	if err != nil {
		return nil, nil, false, errors.New("mise is not available (" + err.Error() + ")")
	}
	// Tools come from the repo's mise.toml only: an empty file stands in for
	// the owner's global mise settings, whose tools (not installed where the
	// check runs, or not writable there) would otherwise be installed first.
	noGlobal := filepath.Join(dir, ".foreman-no-global.toml")
	if err := os.WriteFile(noGlobal, nil, 0o600); err != nil {
		return nil, nil, false, errors.New("cannot prepare the tool environment (" + FirstLine(err.Error()) + ")")
	}
	// mise writes its trust record (MISE_YES trusts on the spot) and its cache
	// below its state and cache directories, by default under the user's home,
	// which a requirement window cannot write. They go into the checkout, which
	// is writable and removed with it; the installed tools stay where mise
	// finds them by default (read only).
	state, cache := filepath.Join(dir, ".foreman-mise-state"), filepath.Join(dir, ".foreman-mise-cache")
	for _, d := range []string{state, cache} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, nil, false, errors.New("cannot prepare the tool environment (" + FirstLine(err.Error()) + ")")
		}
	}
	// Nothing is installed or downloaded (D-620, as for the pipeline's own
	// sessions, D-381): the data directory is not writable in a window, and a
	// tool mise cannot resolve there must not turn into an install attempt that
	// fails the whole environment.
	env = append(env, "MISE_TRUSTED_CONFIG_PATHS="+dir, "MISE_YES=1", "MISE_GLOBAL_CONFIG_FILE="+noGlobal,
		"MISE_STATE_DIR="+state, "MISE_CACHE_DIR="+cache,
		"MISE_OFFLINE=1", "MISE_AUTO_INSTALL=0", "MISE_EXEC_AUTO_INSTALL=0", "MISE_NOT_FOUND_AUTO_INSTALL=0")
	return env, []string{mise, "exec", "--"}, false, nil
}

// Probe starts `true` through prefix: it cannot fail by itself, so a non-zero
// exit or a start failure means the tool environment could not be built (mise
// failed before the command). It returns why, or "". With no prefix (no mise)
// there is nothing to probe.
func (a Acc) Probe(ctx context.Context, dir string, env, prefix []string) string {
	if len(prefix) == 0 {
		return ""
	}
	out, exit, err := a.Exec(ctx, dir, env, append(slices.Clone(prefix), "true"))
	switch {
	case err != nil:
		return "the tool environment could not be started (" + FirstLine(err.Error()) + ")"
	case exit != 0:
		return fmt.Sprintf("the tool environment could not be built (mise exited %d): %s", exit, strings.Join(LastLines(out, Tail), " | "))
	}
	return ""
}

// Missing lists the tools the checkout's mise.toml pins that are not installed
// where mise looks (`mise ls --missing`, one per line), or nil. Such a tool
// does not stop the commands (mise only warns and they run on what is there,
// as in the pipeline), but the caller says so, so a failure that follows is
// understood.
func (a Acc) Missing(ctx context.Context, dir string, env, prefix []string) []string {
	if len(prefix) == 0 {
		return nil
	}
	out, exit, err := a.Exec(ctx, dir, env, []string{prefix[0], "ls", "--missing"})
	if err != nil || exit != 0 {
		return nil
	}
	var tools []string
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) >= 2 {
			tools = append(tools, f[0]+"@"+f[1])
		}
	}
	return tools
}

// Sh runs one shell line in dir with the environment of Tools.
func (a Acc) Sh(ctx context.Context, dir string, env, prefix []string, line string) (string, int, error) {
	return a.Exec(ctx, dir, env, append(slices.Clone(prefix), "/bin/sh", "-c", line))
}

// Tail is how many trailing output lines of a failed command are shown.
const Tail = 10

// Prepare runs the install steps the acceptance stage runs before an
// acceptance command (D-322), planned by the same code, in the checkout:
// without them a command that needs installed dependencies fails on a clean
// checkout for a reason that is not the caller's (D-424). It returns why the
// environment could not be prepared, or "".
func (a Acc) Prepare(ctx context.Context, dir string, env, prefix []string, override map[string]model.ProfileOverride) string {
	profiles, err := schema.LoadEmbedded()
	if err != nil {
		return "cannot read the language profiles (" + FirstLine(err.Error()) + ")"
	}
	steps, err := stagecheck.PrepareSteps(ctx, dir, profiles, override)
	if err != nil {
		return "cannot plan the preparation (" + FirstLine(err.Error()) + ")"
	}
	for _, st := range steps {
		cmd := strings.Join(st.Argv, " ")
		out, exit, err := a.Exec(ctx, filepath.Join(dir, st.Dir), env, append(slices.Clone(prefix), st.Argv...))
		switch {
		case err != nil:
			return "preparation step `" + cmd + "` in " + st.Dir + " could not be started (" + FirstLine(err.Error()) + ")"
		case exit != 0:
			return fmt.Sprintf("preparation step `%s` in %s failed (exit %d): %s", cmd, st.Dir, exit, strings.Join(LastLines(out, Tail), " | "))
		}
	}
	return ""
}

// FirstLine is s up to its first newline.
func FirstLine(s string) string { return strings.SplitN(s, "\n", 2)[0] }

// LastLines is the last n lines of s, trailing newlines dropped.
func LastLines(s string, n int) []string {
	lines := strings.Split(strings.TrimRight(s, "\r\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}
