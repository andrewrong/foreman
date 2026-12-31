// Package agy is the one-shot consult of the Antigravity CLI (D-426): a single,
// tool-less question with the reply as text, for requirement windows only. It
// is no pipeline adapter (D-037, D-043, D-293): no RunSpec, no lease, no quota
// window, and Antigravity stays out of the pipeline. The CLI and the owner's
// login stay on foremand's side; a sandboxed window only ever gets the reply.
// The CLI itself runs inside a sandbox the caller provides (Box, D-711).
package agy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Command is the CLI foremand finds on its PATH.
const Command = "agy"

// PromptLimit is the largest prompt in bytes; a larger prompt is refused, never
// truncated.
const PromptLimit = 900 * 1024

// DirectAnswer leads every prompt (D-430): in plan mode the CLI otherwise
// writes its answer into a plan file under its own home and asks for
// confirmation, which a sandboxed window can neither read nor answer.
const DirectAnswer = "Answer directly in text, in this reply. Answer the request below completely; " +
	"do not use tools, do not write files or plans, " +
	"and do not ask for confirmation.\n\n"

// printTimeout is the CLI's own cap; the caller's context is the real one.
const printTimeout = "15m"

// Spec is one consult: Model is optional (the CLI's own default).
type Spec struct {
	Model  string
	Prompt string
}

// Consult runs one-shot consults. Command overrides the CLI path (foremand has
// no mise-activated PATH); Home is the dedicated directory holding the owner's
// agy login, and Box runs the CLI: without either no consult runs. Tag marks
// the scratch directories of one daemon, for Sweep. Usage keeps foremand's own
// HOME.
type Consult struct {
	Command, Home, Tag string
	Box                Box
}

// Call is one run of the CLI: Scratch is an empty directory of its own, removed
// afterwards, Home the HOME of this call alone inside it, Login the dedicated
// home and Shared the files of it this call reaches through links in Home.
type Call struct {
	Program        string
	Args           []string
	Home, Scratch  string
	Login          string
	Shared         []string
	Stdin          io.Reader
	Stdout, Stderr io.Writer
}

// Box runs a Call where it can reach nothing but Scratch and Shared (D-711).
type Box interface {
	Run(ctx context.Context, c Call) error
}

// Oneshot runs agy once and returns its reply. A non-zero exit, a killed run
// (ctx done), an oversize prompt or an empty reply is an error.
func (c Consult) Oneshot(ctx context.Context, s Spec) (string, error) {
	switch {
	case len(s.Prompt) > PromptLimit:
		return "", fmt.Errorf("agy: prompt of %d bytes is over the %d byte limit", len(s.Prompt), PromptLimit)
	case c.Home == "":
		return "", errors.New("agy: no dedicated home, nothing is sent (owner action: set window.agy_home in runtime.toml, D-711)")
	case c.Box == nil:
		return "", errors.New("agy: no sandbox to run in, nothing is sent (D-711)")
	}
	bin := c.Command
	if bin == "" {
		bin = Command
	}
	// Not os.TempDir: the sandbox puts a unix socket under here, and the path of
	// one is bounded (103 bytes on macOS).
	dir, err := os.MkdirTemp(scratchRoot, scratchPrefix+c.Tag+"-")
	if err != nil {
		return "", fmt.Errorf("agy: %w", err)
	}
	defer os.RemoveAll(dir)
	home := filepath.Join(dir, "h")
	token, err := ownHome(c.Home, home)
	if err != nil {
		return "", err
	}
	// Before the scratch directory goes: what the CLI renewed is kept.
	defer keepLogin(filepath.Join(home, tokenFile), token)
	// The prompt goes on stdin, one stream-json message, so that it is in no
	// process table.
	msg, err := json.Marshal(userMessage{Event: "user", Message: message{Role: "user", Content: DirectAnswer + s.Prompt}})
	if err != nil {
		return "", fmt.Errorf("agy: %w", err)
	}
	// plan is the CLI's read-only execution mode: no tool edits a file or runs
	// a command, and print mode cannot ask. no-server keeps it from handing the
	// work to a shared server that runs outside the sandbox.
	args := []string{"--mode", "plan", "--no-server", "--input-format", "stream-json", "--output-format", "stream-json", "--print-timeout", printTimeout}
	if s.Model != "" {
		args = append(args, "--model", s.Model)
	}
	args = append(args, "-p", "")
	var stdout, stderr bytes.Buffer
	if err := c.Box.Run(ctx, Call{Program: bin, Args: args, Home: home, Scratch: dir, Login: c.Home, Shared: []string{token},
		Stdin: bytes.NewReader(append(msg, '\n')), Stdout: &stdout, Stderr: &stderr}); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("agy: %w", ctx.Err())
		}
		return "", fmt.Errorf("agy: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return reply(stdout.String())
}

type userMessage struct {
	Event   string  `json:"event"`
	Message message `json:"message"`
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// reply reads the answer from the CLI's stream of JSON events (D-430): the
// response of its successful result. Output without one is an error that
// carries the raw stdout; a response that only points at a plan file is an
// error too, since the file lives under the agy home, which neither the window
// nor foremand reads.
func reply(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	var out string
	for _, line := range strings.Split(raw, "\n") {
		var doc struct {
			Event  string `json:"event"`
			Result struct {
				Status   string `json:"status"`
				Response string `json:"response"`
			} `json:"result"`
		}
		if json.Unmarshal([]byte(line), &doc) == nil && doc.Event == "result" && doc.Result.Status == "SUCCESS" {
			out = strings.TrimSpace(doc.Result.Response)
		}
	}
	if out == "" {
		if raw == "" {
			return "", errors.New("agy: empty reply")
		}
		// The end of the stream is where a failed run says why.
		if len(raw) > 2000 {
			raw = "..." + raw[len(raw)-2000:]
		}
		return "", fmt.Errorf("agy: output has no successful result; raw stdout: %s", raw)
	}
	if strings.Contains(out, "implementation_plan.md") {
		return "", fmt.Errorf("agy: the reply only points at a plan file under the agy home, not an answer: %s", out)
	}
	return out, nil
}
