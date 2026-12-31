package agy

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fake writes an executable shell script standing in for the agy CLI: a real
// child process, so argv, stdin, working directory and exit code are real.
func fake(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// answer is the shell line that ends a stream-json run with this response.
func answer(response string) string {
	return "cat <<'EOF'\n{\"event\":\"init\"}\n{\"event\":\"result\",\"result\":{\"status\":\"SUCCESS\",\"response\":\"" + response + "\"}}\nEOF\n"
}

// box runs the call without a sandbox and remembers it.
type box struct{ last Call }

func (b *box) Run(ctx context.Context, c Call) error {
	b.last = c
	cmd := exec.CommandContext(ctx, c.Program, c.Args...)
	cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = c.Scratch, c.Stdin, c.Stdout, c.Stderr
	return cmd.Run()
}

// login is a dedicated home holding a made-up login.
func login(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	p := filepath.Join(home, tokenFile)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("made-up-login\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

func consult(t *testing.T, bin string) Consult {
	return Consult{Command: bin, Home: login(t), Box: &box{}}
}

// The prompt reaches agy as one stream-json line on stdin, behind the
// direct-answer instruction, and never as an argument; the run is in the
// read-only mode, on a server of its own, in an empty directory that is removed.
// test:agy-oneshot-prompt-goes-on-stdin-not-argv (D-711)
func TestAgyOneshotPromptGoesOnStdinNotArgv(t *testing.T) {
	rec := filepath.Join(t.TempDir(), "rec")
	bin := fake(t, `{ echo "ARGS:$*"; printf 'STDIN:%s\n' "$(cat)"; echo "LS:$(ls -A | wc -l | tr -d ' ')"; } > "`+rec+`"
`+answer("the reply"))
	b := &box{}
	home := login(t)
	got, err := Consult{Command: bin, Home: home, Box: b}.Oneshot(context.Background(), Spec{Model: "agy-x", Prompt: "secret prompt \"text\"\nline two"})
	if err != nil || got != "the reply" {
		t.Fatalf("reply %q, %v", got, err)
	}
	raw, _ := os.ReadFile(rec)
	args, stdin, _ := strings.Cut(string(raw), "\nSTDIN:")
	for _, want := range []string{"--model agy-x", "--mode plan", "--no-server", "--input-format stream-json", "--output-format stream-json", "--print-timeout"} {
		if !strings.Contains(args, want) {
			t.Errorf("argv %q lacks %q", args, want)
		}
	}
	if strings.Contains(args, "secret") || strings.Contains(args, "Answer directly") {
		t.Errorf("the prompt is in argv: %q", args)
	}
	line, _, _ := strings.Cut(stdin, "\n")
	if !strings.HasPrefix(line, `{"event":"user","message":{"role":"user","content":"Answer directly in text`) || !strings.HasSuffix(line, `secret prompt \"text\"\nline two"}}`) {
		t.Errorf("stdin %q", line)
	}
	for _, want := range []string{"do not use tools", "do not write files or plans"} {
		if !strings.Contains(line, want) {
			t.Errorf("instruction lacks %q", want)
		}
	}
	// This box runs in the scratch directory, which holds the call's HOME alone.
	if !strings.Contains(stdin, "LS:1") {
		t.Errorf("scratch holds more than the HOME: %q", stdin)
	}
	if b.last.Login != home || b.last.Home != filepath.Join(b.last.Scratch, "h") || b.last.Program != bin ||
		len(b.last.Shared) != 1 || b.last.Shared[0] != filepath.Join(home, tokenFile) {
		t.Errorf("call %+v", b.last)
	}
	// The sandbox puts a unix socket under <scratch>/tmp, and macOS takes 103 bytes.
	if sock := "/private" + b.last.Scratch + "/tmp/srt-mux-4194304-0.sock"; len(sock) > 103 {
		t.Errorf("scratch too deep for a socket: %s", sock)
	}
	if _, err := os.Stat(b.last.Scratch); err == nil {
		t.Errorf("temporary directory %s was not removed", b.last.Scratch)
	}
}

// Without a sandbox or a dedicated home nothing runs; a prompt over the limit
// is refused, not truncated.
// test:agy-oneshot-refuses-without-box-or-home (D-711)
func TestAgyOneshotRefusesWithoutBoxOrHome(t *testing.T) {
	rec := filepath.Join(t.TempDir(), "rec")
	bin := fake(t, `echo ran > "`+rec+`"
`+answer("ok"))
	for name, c := range map[string]Consult{"no box": {Command: bin, Home: "/srv/example/agy-home"}, "no home": {Command: bin, Box: &box{}}} {
		if _, err := c.Oneshot(context.Background(), Spec{Prompt: "x"}); err == nil {
			t.Errorf("%s: ran", name)
		}
	}
	if _, err := consult(t, bin).Oneshot(context.Background(), Spec{Prompt: strings.Repeat("a", PromptLimit+1)}); err == nil {
		t.Error("a prompt over the limit must be an error")
	}
	if _, err := os.Stat(rec); err == nil {
		t.Error("agy was started")
	}
}

// A failing CLI is an error that carries its stderr, not an empty reply.
// test:agy-oneshot-failure-is-error (D-426)
func TestAgyOneshotFailureIsError(t *testing.T) {
	got, err := consult(t, fake(t, "echo 'not logged in' >&2\nexit 3\n")).Oneshot(context.Background(), Spec{Prompt: "x"})
	if err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("got %q, %v: want an error with the CLI's stderr", got, err)
	}
	if _, err := consult(t, filepath.Join(t.TempDir(), "absent")).Oneshot(context.Background(), Spec{Prompt: "x"}); err == nil {
		t.Error("a missing CLI must be an error")
	}
	for name, body := range map[string]string{"empty-stdout": "exit 0\n", "blank-response": answer("  ")} {
		if _, err := consult(t, fake(t, body)).Oneshot(context.Background(), Spec{Prompt: "x"}); err == nil {
			t.Errorf("%s: an empty reply must be an error", name)
		}
	}
}

// Output without a successful result is a clear error that still shows the raw
// stdout; a reply that points at a plan file under the agy home is an error
// saying so (the window cannot read it, and foremand does not).
// test:agy-oneshot-bad-output-is-clear-error (D-430)
func TestAgyOneshotBadOutputIsClearError(t *testing.T) {
	for name, c := range map[string]struct{ out, want string }{
		"no-result": {`{"event":"init","conversation_id":"c1"}`, `"conversation_id":"c1"`},
		"not-json":  {`plain words`, `plain words`},
		"failed":    {`{"event":"result","result":{"status":"ERROR","response":"half","error":"quota"}}`, `quota`},
		"plan-file": {`{"event":"result","result":{"status":"SUCCESS","response":"see [implementation_plan.md](file:///agy-home/brain/u1/implementation_plan.md)"}}`, "plan file"},
	} {
		got, err := consult(t, fake(t, "cat <<'EOF'\n"+c.out+"\nEOF\n")).Oneshot(context.Background(), Spec{Prompt: "x"})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %q, %v: want an error containing %q", name, got, err, c.want)
		}
		if got != "" {
			t.Errorf("%s: reply %q must be empty on error", name, got)
		}
	}
}

// A call that fails or is cancelled leaves no HOME behind, and the start of a
// daemon removes what an earlier one of the same tag left.
// test:agy-oneshot-removes-its-home-when-it-fails (D-711)
func TestAgyOneshotRemovesItsHomeWhenItFails(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for name, c := range map[string]struct {
		ctx  context.Context
		body string
	}{"exit": {context.Background(), "echo x > \"$PWD/kept\"; exit 3\n"}, "cancelled": {ctx, "exit 0\n"}} {
		b := &box{}
		if _, err := (Consult{Command: fake(t, c.body), Home: login(t), Box: b}).Oneshot(c.ctx, Spec{Prompt: "x"}); err == nil {
			t.Errorf("%s: no error", name)
		}
		if _, err := os.Stat(b.last.Scratch); b.last.Scratch == "" || err == nil {
			t.Errorf("%s: %q was not removed", name, b.last.Scratch)
		}
	}
}
