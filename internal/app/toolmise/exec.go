package toolmise

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// ExecMise runs the real mise program. foremand itself is not sandboxed, so
// installs and lookups run directly. Only stdout is a result: mise prints its
// own warnings (a newer mise exists, ...) on stderr.
type ExecMise struct {
	Bin string // "" means mise from PATH
}

// Latest is `mise latest <tool>`.
func (m ExecMise) Latest(ctx context.Context, tool string) (string, error) {
	return m.run(ctx, "latest", tool)
}

// Install is `mise install <tool>@<version>`.
func (m ExecMise) Install(ctx context.Context, tool, version string) error {
	_, err := m.run(ctx, "install", tool+"@"+version)
	return err
}

// Where is `mise where <tool>@<version>`: the install directory.
func (m ExecMise) Where(ctx context.Context, tool, version string) (string, error) {
	out, err := m.run(ctx, "where", tool+"@"+version)
	return strings.TrimSpace(out), err
}

func (m ExecMise) run(ctx context.Context, args ...string) (string, error) {
	bin := m.Bin
	if bin == "" {
		bin = "mise"
	}
	return runCmd(ctx, "mise "+args[0], bin, args...)
}

// ExecRunner runs a hook argv: no shell, no PATH search beyond what exec does
// for a bare name (the config requires an absolute program path).
type ExecRunner struct{}

// Run executes argv and reports its output tail when it fails.
func (ExecRunner) Run(ctx context.Context, argv []string) error {
	if len(argv) == 0 {
		return errors.New("empty hook argv")
	}
	_, err := runCmd(ctx, "hook "+argv[0], argv[0], argv[1:]...)
	return err
}

// killGrace is how long after the context ends a process that holds the output
// pipes open is waited for before they are closed on it.
const killGrace = 5 * time.Second

func runCmd(ctx context.Context, what, bin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	cmd.WaitDelay = killGrace
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("%s: %w: %s", what, err, tail(errb.String()+out.String()))
	}
	return out.String(), nil
}

// tail keeps the end of a command's output, where the reason usually is.
func tail(s string) string {
	s = strings.TrimSpace(s)
	const keep = 400
	if len(s) > keep {
		s = "..." + s[len(s)-keep:]
	}
	return s
}
