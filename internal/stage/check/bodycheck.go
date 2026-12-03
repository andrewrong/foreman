package check

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

// BodyCheck is one run of the project's pr.body_check (D-165): the command
// validates the pull request body that foreman generated against what the
// project's CI would check, before the PR is opened or updated.
type BodyCheck struct {
	// Argv is the command; it runs in a throwaway checkout of Head (the
	// requirement branch tip, with the default branch available as
	// origin/<default> and <default>) under the same sandbox as L0.
	Argv []string
	Head string
	Body string
	// WorkRoot is a directory foremand owns; the run makes and removes a
	// subdirectory of it.
	WorkRoot string
}

// BodyCheckResult is what the command said (see stage/context).
type BodyCheckResult = ctxmd.BodyCheckResult

// BodyCheckBodyEnv, BodyCheckHeadEnv and BodyCheckBaseEnv name what the
// command gets besides the body on stdin: the file holding the same body, the
// head sha, and the default branch name.
const (
	BodyCheckBodyEnv = "FOREMAN_PR_BODY_FILE"
	BodyCheckHeadEnv = "FOREMAN_PR_HEAD"
	BodyCheckBaseEnv = "FOREMAN_PR_BASE"
)

const (
	bodyCheckOutputBytes  = 1500
	bodyDeriveStdoutBytes = 8192 // pr.body_derive (D-258) reads stdout lines
)

// RunBodyCheck runs c. A non-zero exit is a result, not an error; an error
// means the command could not be run at all (checkout, sandbox, no such
// program) or was killed, which is the environment and not the body.
func RunBodyCheck(ctx context.Context, env Env, c BodyCheck) (BodyCheckResult, error) {
	if len(c.Argv) == 0 || c.Argv[0] == "" {
		return BodyCheckResult{}, fmt.Errorf("body check: empty command")
	}
	if err := os.MkdirAll(c.WorkRoot, 0o700); err != nil {
		return BodyCheckResult{}, err
	}
	runDir, err := os.MkdirTemp(c.WorkRoot, "b")
	if err != nil {
		return BodyCheckResult{}, err
	}
	defer os.RemoveAll(runDir)
	pol, cleanup, err := sandboxFor(ctx, env, filepath.Base(runDir)[:9], runDir, "work", c.Head, true, true)
	defer cleanup()
	if err != nil {
		return BodyCheckResult{}, err
	}
	bodyFile := filepath.Join(runDir, "pr-body.md")
	if err := os.WriteFile(bodyFile, []byte(c.Body), 0o600); err != nil {
		return BodyCheckResult{}, err
	}
	var st bodyStreams
	exit, err := env.Launcher.Run(ctx, pol, c.Argv, launch.IO{Stdin: strings.NewReader(c.Body), Stdout: streamWriter{&st, true}, Stderr: streamWriter{&st, false},
		ExtraEnv: map[string]string{BodyCheckBodyEnv: bodyFile, BodyCheckHeadEnv: c.Head, BodyCheckBaseEnv: env.Integ.Default}})
	switch {
	case err != nil:
		return BodyCheckResult{}, fmt.Errorf("body check %q: %w", c.Argv[0], err)
	case exit.Signaled:
		return BodyCheckResult{}, fmt.Errorf("body check %q was killed", c.Argv[0])
	}
	text := cutTail(logTail(privguard.Redact(st.out.String())), bodyCheckOutputBytes)
	so := privguard.Redact(st.stdout.String())
	if len(so) > bodyDeriveStdoutBytes {
		so = so[:bodyDeriveStdoutBytes]
	}
	return BodyCheckResult{Passed: exit.Code == 0, Code: exit.Code, Output: text, Stdout: so}, nil
}

// BodyChecker is Env turned into the runner stage/integrate takes: the command
// runs under workRoot.
func (e Env) BodyChecker(workRoot string) func(ctx context.Context, argv []string, head, body string) (BodyCheckResult, error) {
	return func(ctx context.Context, argv []string, head, body string) (BodyCheckResult, error) {
		return RunBodyCheck(ctx, e, BodyCheck{Argv: argv, Head: head, Body: body, WorkRoot: workRoot})
	}
}

// bodyStreams collects the two output streams of the command: out holds both in
// arrival order, stdout only the first. The launcher copies the streams from
// separate goroutines, so every write is under one lock.
type bodyStreams struct {
	mu          sync.Mutex
	out, stdout bytes.Buffer
}

type streamWriter struct {
	s      *bodyStreams
	stdout bool
}

func (w streamWriter) Write(p []byte) (int, error) {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	if w.stdout {
		w.s.stdout.Write(p)
	}
	return w.s.out.Write(p)
}
