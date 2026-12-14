package gemini

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fake writes an executable shell script standing in for the gemini CLI: a real
// child process, so argv, stdin, working directory and exit code are real.
func fake(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "gemini")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// The prompt reaches the CLI on stdin (never in argv, where ps would show it),
// the CLI runs in an empty directory of its own, and its stdout is the reply.
// test:gemini-oneshot-runs-cli-with-prompt-on-stdin (D-426)
func TestGeminiOneshotRunsCliWithPromptOnStdin(t *testing.T) {
	rec := filepath.Join(t.TempDir(), "rec")
	bin := fake(t, `{ echo "ARGS:$*"; echo "PWD:$(pwd)"; echo "LS:$(ls -A | wc -l | tr -d ' ')"; } > "`+rec+`"
cat | tr a-z A-Z
`)
	got, err := Consult{Command: bin}.Oneshot(context.Background(), Spec{Model: "gemini-x", Prompt: "secret prompt text"})
	if err != nil {
		t.Fatal(err)
	}
	if got != "SECRET PROMPT TEXT" {
		t.Errorf("reply %q: want the stdout of the CLI, which echoed stdin", got)
	}
	raw, _ := os.ReadFile(rec)
	r := string(raw)
	if !strings.Contains(r, "-m gemini-x") || !strings.Contains(r, "-p ") {
		t.Errorf("argv %q lacks -p or -m", r)
	}
	// Headless mode must not run tools or edit files (checked against gemini 0.54).
	if !strings.Contains(r, "--approval-mode plan") || !strings.Contains(r, "--skip-trust") {
		t.Errorf("argv %q lacks the read-only approval mode or the trust skip", r)
	}
	if strings.Contains(r, "secret prompt") {
		t.Errorf("prompt text leaked into argv: %q", r)
	}
	if !strings.Contains(r, "LS:0") {
		t.Errorf("working directory is not empty: %q", r)
	}
	pwd := strings.TrimPrefix(strings.Split(r, "\n")[1], "PWD:")
	if _, err := os.Stat(pwd); err == nil {
		t.Errorf("temporary working directory %s was not removed", pwd)
	}
}

// A failing CLI is an error that carries its stderr, not an empty reply.
// test:gemini-oneshot-failure-is-error (D-426)
func TestGeminiOneshotFailureIsError(t *testing.T) {
	bin := fake(t, "echo 'not logged in' >&2\nexit 3\n")
	got, err := Consult{Command: bin}.Oneshot(context.Background(), Spec{Prompt: "x"})
	if err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("got %q, %v: want an error with the CLI's stderr", got, err)
	}
	if _, err := (Consult{Command: filepath.Join(t.TempDir(), "absent")}).Oneshot(context.Background(), Spec{Prompt: "x"}); err == nil {
		t.Error("a missing CLI must be an error")
	}
	empty := fake(t, "cat >/dev/null\n")
	if _, err := (Consult{Command: empty}).Oneshot(context.Background(), Spec{Prompt: "x"}); err == nil {
		t.Error("an empty reply must be an error")
	}
}
