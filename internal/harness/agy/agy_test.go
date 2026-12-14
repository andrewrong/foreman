package agy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fake writes an executable shell script standing in for the agy CLI: a real
// child process, so argv, environment, working directory and exit code are real.
func fake(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// agy takes the prompt as the last argument of -p (it never reads stdin), runs
// in a read-only mode in an empty directory of its own, with the owner's agy
// home as HOME, and its stdout is the reply.
// test:agy-oneshot-runs-cli-with-prompt-as-last-argument (D-426)
func TestAgyOneshotRunsCliWithPromptAsLastArgument(t *testing.T) {
	rec := filepath.Join(t.TempDir(), "rec")
	bin := fake(t, `{ echo "ARGS:$*"; echo "LAST:$(for a; do l=$a; done; echo "$l")"; echo "PWD:$(pwd)"; echo "LS:$(ls -A | wc -l | tr -d ' ')"; echo "HOME:$HOME"; } > "`+rec+`"
echo "the reply"
`)
	got, err := Consult{Command: bin, Home: "/srv/example/agy-home"}.Oneshot(context.Background(), Spec{Model: "agy-x", Prompt: "secret prompt text"})
	if err != nil {
		t.Fatal(err)
	}
	if got != "the reply" {
		t.Errorf("reply %q: want the stdout of the CLI", got)
	}
	raw, _ := os.ReadFile(rec)
	r := string(raw)
	if !strings.Contains(r, "--model agy-x") || !strings.Contains(r, "-p secret prompt text") {
		t.Errorf("argv %q lacks --model or -p <prompt>", r)
	}
	if !strings.Contains(r, "LAST:secret prompt text") {
		t.Errorf("the prompt is not the last argument: %q", r)
	}
	// Print mode must not run tools or edit files: plan is the read-only mode.
	if !strings.Contains(r, "--mode plan") {
		t.Errorf("argv %q lacks the read-only mode", r)
	}
	if !strings.Contains(r, "HOME:/srv/example/agy-home") {
		t.Errorf("HOME is not the configured agy home: %q", r)
	}
	if !strings.Contains(r, "LS:0") {
		t.Errorf("working directory is not empty: %q", r)
	}
	pwd := strings.TrimPrefix(strings.Split(r, "\n")[2], "PWD:")
	if _, err := os.Stat(pwd); err == nil {
		t.Errorf("temporary working directory %s was not removed", pwd)
	}
}

// Without a configured home the CLI keeps foremand's own HOME, and a prompt
// over the argument limit is refused, not truncated.
// test:agy-oneshot-home-default-and-arg-limit (D-426)
func TestAgyOneshotHomeDefaultAndArgLimit(t *testing.T) {
	rec := filepath.Join(t.TempDir(), "rec")
	t.Setenv("HOME", "/srv/example/own-home")
	bin := fake(t, `echo "$HOME" > "`+rec+`"
echo ok
`)
	if _, err := (Consult{Command: bin}).Oneshot(context.Background(), Spec{Prompt: "x"}); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(rec); strings.TrimSpace(string(raw)) != "/srv/example/own-home" {
		t.Errorf("HOME %q, want the inherited one", raw)
	}
	if _, err := (Consult{Command: bin}).Oneshot(context.Background(), Spec{Prompt: strings.Repeat("a", ArgLimit+1)}); err == nil {
		t.Error("a prompt over the argument limit must be an error")
	}
}

// A failing CLI is an error that carries its stderr, not an empty reply.
// test:agy-oneshot-failure-is-error (D-426)
func TestAgyOneshotFailureIsError(t *testing.T) {
	bin := fake(t, "echo 'not logged in' >&2\nexit 3\n")
	got, err := Consult{Command: bin}.Oneshot(context.Background(), Spec{Prompt: "x"})
	if err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("got %q, %v: want an error with the CLI's stderr", got, err)
	}
	if _, err := (Consult{Command: filepath.Join(t.TempDir(), "absent")}).Oneshot(context.Background(), Spec{Prompt: "x"}); err == nil {
		t.Error("a missing CLI must be an error")
	}
	empty := fake(t, "exit 0\n")
	if _, err := (Consult{Command: empty}).Oneshot(context.Background(), Spec{Prompt: "x"}); err == nil {
		t.Error("an empty reply must be an error")
	}
}
