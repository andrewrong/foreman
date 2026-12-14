// Package agy is the one-shot consult of the Antigravity CLI (D-426): a single,
// tool-less question with the reply as text, for requirement windows only. It
// is no pipeline adapter (D-037, D-043, D-293): no RunSpec, no lease, no quota
// window, and Antigravity stays out of the pipeline. The CLI and the owner's
// login stay on foremand's side; a sandboxed window only ever gets the reply.
package agy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Command is the CLI foremand finds on its PATH.
const Command = "agy"

// ArgLimit is the largest prompt in bytes: agy reads the prompt from its
// command line, which the operating system bounds. A larger prompt is refused,
// never truncated.
const ArgLimit = 900 * 1024

// Spec is one consult: Model is optional (the CLI's own default).
type Spec struct {
	Model  string
	Prompt string
}

// Consult runs one-shot consults. Command overrides the CLI path (foremand has
// no mise-activated PATH); Home, when set, is the HOME of the CLI, where the
// owner's dedicated agy login lives instead of the personal home.
type Consult struct{ Command, Home string }

// Oneshot runs agy once in an empty temporary directory and returns its reply.
// A non-zero exit, a killed run (ctx done), an oversize prompt or an empty
// reply is an error.
func (c Consult) Oneshot(ctx context.Context, s Spec) (string, error) {
	if len(s.Prompt) > ArgLimit {
		return "", fmt.Errorf("agy: prompt of %d bytes is over the %d byte argument limit", len(s.Prompt), ArgLimit)
	}
	bin := c.Command
	if bin == "" {
		bin = Command
	}
	dir, err := os.MkdirTemp("", "foreman-agy-")
	if err != nil {
		return "", fmt.Errorf("agy: %w", err)
	}
	defer os.RemoveAll(dir)
	// plan is the CLI's read-only execution mode: no tool edits a file or runs
	// a command, and print mode cannot ask. agy does not read stdin, so the
	// prompt is the last argument.
	args := []string{"--mode", "plan"}
	if s.Model != "" {
		args = append(args, "--model", s.Model)
	}
	args = append(args, "-p", s.Prompt)
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.WaitDelay = 2 * time.Second // a killed CLI's children must not hold the pipes open
	if c.Home != "" {
		cmd.Env = append(os.Environ(), "HOME="+c.Home)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("agy: %w", ctx.Err())
		}
		return "", fmt.Errorf("agy: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	out := strings.TrimSpace(stdout.String())
	if out == "" {
		return "", errors.New("agy: empty reply")
	}
	return out, nil
}
