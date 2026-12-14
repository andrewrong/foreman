// Package gemini is the one-shot consult of the Gemini CLI (D-426): a single,
// tool-less question with the reply as text. It is no pipeline adapter (D-037,
// D-459): no RunSpec, no lease, no quota window. The CLI and the owner's login
// stay on foremand's side; a sandboxed window only ever gets the reply.
package gemini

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
const Command = "gemini"

// instruction is the whole of -p: the request itself is on stdin, so it never
// shows up in the process table.
const instruction = "Answer the request given on stdin."

// Spec is one consult: Model is optional (the CLI's own default), Prompt is fed
// on stdin.
type Spec struct {
	Model  string
	Prompt string
}

// Consult runs one-shot consults. Command overrides the CLI path (tests, a
// machine where gemini is not on PATH).
type Consult struct{ Command string }

// Oneshot runs gemini once in an empty temporary directory and returns its
// reply. A non-zero exit, a killed run (ctx done) or an empty reply is an error.
func (c Consult) Oneshot(ctx context.Context, s Spec) (string, error) {
	bin := c.Command
	if bin == "" {
		bin = Command
	}
	dir, err := os.MkdirTemp("", "foreman-gemini-")
	if err != nil {
		return "", fmt.Errorf("gemini: %w", err)
	}
	defer os.RemoveAll(dir)
	// plan is the CLI's read-only approval mode: no tool edits a file or runs a
	// command, and headless mode cannot ask. --skip-trust stops the untrusted-
	// folder prompt for the empty directory.
	args := []string{"--approval-mode", "plan", "--skip-trust", "-p", instruction}
	if s.Model != "" {
		args = append([]string{"-m", s.Model}, args...)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.WaitDelay = 2 * time.Second // a killed CLI's children must not hold the pipes open
	cmd.Stdin = strings.NewReader(s.Prompt)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("gemini: %w", ctx.Err())
		}
		return "", fmt.Errorf("gemini: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	out := strings.TrimSpace(stdout.String())
	if out == "" {
		return "", errors.New("gemini: empty reply")
	}
	return out, nil
}
