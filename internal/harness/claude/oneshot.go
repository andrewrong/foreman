package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"
)

// OneshotSpec is a single, tool-less consult of the model (D-267): a clean
// context with no settings, no MCP servers, no slash commands and no tools.
type OneshotSpec struct {
	Model  string
	System string
	Prompt string // fed on stdin
	// NoSession keeps the CLI from saving a transcript of the call (D-660).
	NoSession bool
	// Effort is the CLI effort level of this call; "" leaves the model default.
	Effort string
}

// OneshotResult is the reply text and what it cost.
type OneshotResult struct {
	Text         string
	CostUSD      float64
	InputTokens  int
	OutputTokens int
}

// Consult runs oneshot consults. It holds no lease: a consult is the owner's
// own tool-less command (foreman ship's advisor review), not a pipeline run.
type Consult struct {
	// Env is added to claude's environment: the alias mapping of runtime.toml
	// [models] (D-582).
	Env map[string]string
}

// Oneshot runs claude once and returns its reply. A non-zero exit, unparsable
// output or an error result is an error: callers tell infrastructure failure
// from a verdict.
func (c Consult) Oneshot(ctx context.Context, s OneshotSpec) (OneshotResult, error) {
	bin, err := Locate()
	if err != nil {
		return OneshotResult{}, err
	}
	args := []string{"-p", "--model", s.Model, "--setting-sources", "", "--strict-mcp-config",
		"--disable-slash-commands", "--tools", "", "--output-format", "json"}
	if s.NoSession {
		args = append(args, "--no-session-persistence")
	}
	if s.System != "" {
		args = append(args, "--system-prompt", s.System)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(cmd.Environ(), "CLAUDE_CODE_DISABLE_ADVISOR_TOOL=1")
	for _, k := range slices.Sorted(maps.Keys(c.Env)) {
		cmd.Env = append(cmd.Env, k+"="+c.Env[k])
	}
	if s.Effort != "" {
		// The variable outranks the flag in the CLI, so a set one is overridden
		// too (D-661).
		cmd.Args = append(cmd.Args, "--effort", s.Effort)
		cmd.Env = append(cmd.Env, "CLAUDE_CODE_EFFORT_LEVEL="+s.Effort)
	}
	cmd.Stdin = strings.NewReader(s.Prompt)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return OneshotResult{}, fmt.Errorf("claude oneshot: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	var j struct {
		Result  string  `json:"result"`
		IsError bool    `json:"is_error"`
		Cost    float64 `json:"total_cost_usd"`
		Usage   struct {
			In  int `json:"input_tokens"`
			Out int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &j); err != nil {
		return OneshotResult{}, fmt.Errorf("claude oneshot: unparsable output: %w", err)
	}
	if j.IsError {
		return OneshotResult{}, fmt.Errorf("claude oneshot: error result: %s", j.Result)
	}
	return OneshotResult{Text: j.Result, CostUSD: j.Cost, InputTokens: j.Usage.In, OutputTokens: j.Usage.Out}, nil
}
