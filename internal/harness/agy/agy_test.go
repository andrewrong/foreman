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
echo '{"response":"the reply"}'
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
	if !strings.Contains(r, "--model agy-x") || !strings.Contains(r, "-p ") || !strings.Contains(r, "secret prompt text") {
		t.Errorf("argv %q lacks --model or -p <prompt>", r)
	}
	last := strings.Split(strings.Split(r, "\nLAST:")[1], "\nPWD:")[0]
	if !strings.HasPrefix(last, DirectAnswer) || !strings.HasSuffix(last, "secret prompt text") {
		t.Errorf("the last argument %q is not the direct-answer instruction followed by the prompt", last)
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
echo '{"response":"ok"}'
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
	for name, body := range map[string]string{"empty-stdout": "exit 0\n", "blank-response": "echo '{\"response\":\"  \"}'\n"} {
		if _, err := (Consult{Command: fake(t, body)}).Oneshot(context.Background(), Spec{Prompt: "x"}); err == nil {
			t.Errorf("%s: an empty reply must be an error", name)
		}
	}
}

// plan mode alone makes agy write its answer into a plan file and ask for
// confirmation (live, 2026-12-14). The consult must ask for a direct text
// answer, read it from the JSON output's response field, never from the
// plan-file notice, and keep the instruction ahead of the caller's prompt.
// test:agy-oneshot-returns-direct-answer-from-json (D-430)
func TestAgyOneshotReturnsDirectAnswerFromJson(t *testing.T) {
	rec := filepath.Join(t.TempDir(), "rec")
	bin := fake(t, `{ echo "ARGS:$*"; echo "STDIN:$(cat | wc -c | tr -d ' ')"; } > "`+rec+`"
echo '{"session":"s1","response":"2","stats":{"tokens":3}}'
`)
	got, err := Consult{Command: bin}.Oneshot(context.Background(), Spec{Model: "m", Prompt: "1+1=?"})
	if err != nil {
		t.Fatal(err)
	}
	if got != "2" {
		t.Errorf("reply %q: want the response field, not the JSON document", got)
	}
	raw, _ := os.ReadFile(rec)
	r := string(raw)
	for _, want := range []string{"--output-format json", "--print-timeout", "--mode plan", "-p ", "STDIN:0"} {
		if !strings.Contains(r, want) {
			t.Errorf("argv %q lacks %q", r, want)
		}
	}
	instr := strings.Index(r, "Answer directly in text")
	ask := strings.Index(r, "1+1=?")
	if instr < 0 || ask < 0 || instr > ask {
		t.Errorf("the direct-answer instruction must precede the prompt: %q", r)
	}
	for _, want := range []string{"do not use tools", "do not write files or plans"} {
		if !strings.Contains(r, want) {
			t.Errorf("instruction lacks %q: %q", want, r)
		}
	}
}

// JSON without a response, or no JSON at all, is a clear error that still
// shows the raw stdout; a reply that points at a plan file under the agy home
// is an error saying so (the window cannot read it, and foremand does not).
// test:agy-oneshot-bad-output-is-clear-error (D-430)
func TestAgyOneshotBadOutputIsClearError(t *testing.T) {
	for name, c := range map[string]struct{ out, want string }{
		"no-response": {`{"session":"s1"}`, `{"session":"s1"}`},
		"not-json":    {`plain words`, `plain words`},
		"plan-file": {`{"response":"created plan [implementation_plan.md](file:///agy-home/brain/u1/implementation_plan.md), please confirm"}`,
			"plan file"},
	} {
		bin := fake(t, "cat <<'EOF'\n"+c.out+"\nEOF\n")
		got, err := Consult{Command: bin}.Oneshot(context.Background(), Spec{Prompt: "x"})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %q, %v: want an error containing %q", name, got, err, c.want)
		}
		if got != "" {
			t.Errorf("%s: reply %q must be empty on error", name, got)
		}
	}
}
