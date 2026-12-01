// Session machinery shared by the code and review stages: it prepares the run
// directory (context.md, prompt), builds the harness Invocation, launches it
// through sandbox/launch and turns result.json into a Result (MD-7: the
// caller, not this package, calls state.Transition).

package context

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// ErrNeedsSandbox is returned instead of launching an adapter that relies on
// the OS sandbox (claude uses --permission-mode bypassPermissions, D-056)
// when the launcher has no srt.
var ErrNeedsSandbox = errors.New("context: adapter needs the srt sandbox but the launcher has none")

// sandboxRequired lists the adapters that must never run unsandboxed.
func sandboxRequired() map[string]bool {
	return map[string]bool{"claude": true}
}

// Defaults for the PP-5 fallback bounds (no adapter can stop mid-run).
const (
	DefaultTimeout  = 45 * time.Minute
	DefaultMaxTurns = 60
)

// Env is what a session needs besides the request.
type Env struct {
	Launcher launch.Launcher
	// Adapter is built by the caller with this Run's gate lease (MD-3).
	Adapter api.Adapter
	// Policy carries the run-independent sandbox inputs (Path, DenyWrite,
	// ProjectCacheDir, hosts ...); SessionRepo and RunTmp are set per Run.
	Policy policy.Inputs
	// Toolchain resolves the tools the session repo declares in mise.toml
	// (D-085); nil means system tools only.
	Toolchain launch.ToolchainSource
	// BaseToolchain resolves the toolchain of the base the session repo started
	// from. A coder Run falls back to it when the session repo's own mise config
	// does not resolve, so the session can start and repair its own edit; it
	// grants only what the base config grants (D-183). nil means no fallback.
	BaseToolchain func(context.Context, Request) (launch.Toolchain, error)
	Timeout       time.Duration
	MaxTurns      int
}

// Request describes one session Run.
type Request struct {
	RunID, StepID string
	Role          api.Role
	Model         string
	RunDir        string // runs/<run id>: also the session's TMPDIR (access.yaml layout)
	SessionRepo   string
	Context       string // rendered context.md
	Prompt        string // role prompt, placed before context.md
	AcceptanceIDs []string
	Extra         map[string]string // adapter-specific (scripted: script path)
}

// Result is a finished session. Parsed is nil when no valid result.json
// exists; Event is then infra or bad_result.
type Result struct {
	Parsed *api.Result
	Event  model.Event
	Exit   launch.Exit
}

// Prepared is a session ready to start: files are written, the Invocation is
// built and the sandbox policy is resolved.
type Prepared struct {
	Inv    api.Invocation
	Policy policy.Policy
}

// Prepare writes context.md, prompt.md and the adapter's files into the run
// directory and resolves the invocation and sandbox policy. It does not start
// anything, so it is safe to repeat.
func (e Env) Prepare(ctx context.Context, r Request) (Prepared, error) {
	if sandboxRequired()[e.Adapter.Name()] && !e.Launcher.Sandboxed() {
		return Prepared{}, ErrNeedsSandbox
	}
	if err := os.MkdirAll(r.RunDir, 0o700); err != nil {
		return Prepared{}, err
	}
	ctxFile, promptFile := filepath.Join(r.RunDir, "context.md"), filepath.Join(r.RunDir, "prompt.md")
	// D-121: the session is told where the run directory is; the prompts name
	// files "in the run directory", and nothing else in its environment says so.
	ctxBody := strings.TrimRight(r.Context, "\n") + "\n\nThe run directory is `" + r.RunDir +
		"`. Write the files this run asks for (result.json, plan.json, draft.json, reply.md) there, not in the repository.\n"
	for path, body := range map[string]string{ctxFile: ctxBody, promptFile: r.Prompt} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			return Prepared{}, err
		}
	}
	timeout, turns := e.Timeout, e.MaxTurns
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	if turns == 0 {
		turns = DefaultMaxTurns
	}
	inv, err := e.Adapter.BuildInvocation(api.RunSpec{
		RunID: r.RunID, Role: r.Role, Model: r.Model, MaxTurns: turns, Timeout: timeout,
		WorkDir: r.SessionRepo, RunDir: r.RunDir, PromptFiles: []string{promptFile, ctxFile}, Extra: r.Extra,
		AcceptanceIDs: r.AcceptanceIDs,
	})
	if err != nil {
		return Prepared{}, fmt.Errorf("context: build invocation: %w", err)
	}
	for _, f := range inv.Files {
		if err := os.WriteFile(f.Path, f.Content, os.FileMode(f.Mode)); err != nil {
			return Prepared{}, err
		}
	}
	in := e.Policy
	in.SessionRepo, in.RunTmp = r.SessionRepo, r.RunDir
	// D-102: TMPDIR is a short directory outside the run dir; foremand removes
	// it when the Run ends.
	if in.ShortTmp, err = launch.EnsureShortTmp(r.RunID, r.RunDir); err != nil {
		return Prepared{}, fmt.Errorf("context: short TMPDIR: %w", err)
	}
	if e.Toolchain != nil {
		tc, err := e.Toolchain.Toolchain(ctx, r.SessionRepo) // D-085: refuses a missing tool
		if err != nil && e.BaseToolchain != nil && ctx.Err() == nil && launch.IsToolchainError(err) {
			if btc, berr := e.BaseToolchain(ctx, r); berr == nil {
				tc, err = btc, nil
			}
		}
		if err != nil {
			return Prepared{}, err
		}
		in = in.WithToolchain(tc.Path, tc.Read)
	}
	if inv.ModelHost != "" {
		in.ModelHost = inv.ModelHost
	}
	in.HarnessPaths = append(append([]string{}, in.HarnessPaths...), inv.ReadPaths...)
	pol, err := policy.New(in)
	if err != nil {
		return Prepared{}, err
	}
	return Prepared{Inv: inv, Policy: pol}, nil
}

// Collect turns the end of a session into a Result. exit is nil when the exit
// status is not known (foremand restarted while the session ran); timedOut
// says foremand killed it for exceeding the invocation timeout. Without a
// valid result.json the event is infra (timeout, non-zero or unknown exit) or
// bad_result (clean exit without a usable result, PP-4).
func (e Env) Collect(r Request, exit *launch.Exit, timedOut bool) Result {
	res := Result{}
	if exit != nil {
		res.Exit = *exit
	}
	// The usage is read whatever the outcome (timeout, crash, bad_result): the
	// tokens were spent all the same (D-091).
	usage := e.usage(filepath.Join(r.RunDir, "stdout.log"))
	if _, err := os.Stat(filepath.Join(r.RunDir, "result.json")); err == nil {
		res = e.readResult(r, res) // a result outranks how the process ended
	} else {
		res.Event.Name, res.Event.Detail = endedWithout(exit, timedOut, "result.json")
	}
	res.Event.Usage = usage
	return res
}

// endedWithout is the event of a session that left no file: infra for a
// timeout, an unknown or a non-zero exit, bad_result for a clean exit (PP-4).
func endedWithout(exit *launch.Exit, timedOut bool, file string) (name, detail string) {
	switch {
	case timedOut:
		return model.EventInfra, "session timed out"
	case exit == nil:
		return model.EventInfra, "session ended without " + file + " (exit status unknown after restart)"
	case exit.Code != 0:
		return model.EventInfra, fmt.Sprintf("session exited with code %d", exit.Code)
	}
	return model.EventBadResult, file + " missing"
}

// CollectRaw is Collect for a role whose output is another file than
// result.json (the planner writes plan.json): it returns the file's bytes, or
// nil and the infra or bad_result event of a session that left none. The event
// carries the usage either way (D-091). Judging the bytes is the caller's.
func (e Env) CollectRaw(r Request, exit *launch.Exit, timedOut bool, file string) ([]byte, model.Event) {
	ev := model.Event{Usage: e.usage(filepath.Join(r.RunDir, "stdout.log"))}
	raw, err := os.ReadFile(filepath.Join(r.RunDir, file))
	if err != nil {
		ev.Name, ev.Detail = endedWithout(exit, timedOut, file)
		return nil, ev
	}
	return raw, ev
}

// RunSession launches the session and waits for it to end (synchronous path,
// for callers that do not supervise a detached process).
func (e Env) RunSession(ctx context.Context, r Request) (Result, error) {
	prep, err := e.Prepare(ctx, r)
	if err != nil {
		return Result{}, err
	}
	// A result.json that already exists belongs to a session that ended before
	// a crash or a failed Transition: read it, never launch a second session
	// for the same run (reconciler: "进程已退出且有 result.json").
	if _, err := os.Stat(filepath.Join(r.RunDir, "result.json")); err == nil {
		return e.Collect(r, nil, false), nil
	}
	stdout, err := os.Create(filepath.Join(r.RunDir, "stdout.log"))
	if err != nil {
		return Result{}, err
	}
	defer stdout.Close()
	stderr, err := os.Create(filepath.Join(r.RunDir, "stderr.log"))
	if err != nil {
		return Result{}, err
	}
	defer stderr.Close()

	runCtx, cancel := context.WithTimeout(ctx, prep.Inv.Timeout)
	defer cancel()
	exit, err := e.Launcher.Run(runCtx, prep.Policy, prep.Inv.Argv, launch.IO{
		Stdin: bytes.NewReader(prep.Inv.Stdin), Stdout: stdout, Stderr: stderr, ExtraEnv: prep.Inv.Env,
		// Sessions run at low priority: their builds and tests must not take
		// the machine from the owner (with GOMAXPROCS from the policy, CF-12).
		Nice: true,
	})
	timedOut := runCtx.Err() != nil && ctx.Err() == nil
	if err != nil && !timedOut {
		return Result{Exit: exit}, fmt.Errorf("context: launch: %w", err)
	}
	return e.Collect(r, &exit, timedOut), nil
}

// readResult validates result.json of an ended session into res.
func (e Env) readResult(r Request, res Result) Result {
	raw, err := os.ReadFile(filepath.Join(r.RunDir, "result.json"))
	if err != nil {
		res.Event = model.Event{Name: model.EventBadResult, Detail: "result.json missing"} // PP-4
		return res
	}
	parsed, err := api.ValidateResult(raw, api.ResultContext{RunID: r.RunID, Role: r.Role, Scope: "step", AcceptanceIDs: r.AcceptanceIDs})
	if err != nil {
		res.Event = model.Event{Name: model.EventBadResult, Detail: err.Error() + rawDiagnosis(raw)}
		return res
	}
	res.Parsed = parsed
	var notes []string // D-107, D-152: logged with the transition
	if len(parsed.Truncated) > 0 {
		notes = append(notes, "truncated "+strings.Join(parsed.Truncated, ", "))
	}
	if len(parsed.Dropped) > 0 {
		notes = append(notes, "dropped malformed "+strings.Join(parsed.Dropped, "; "))
	}
	res.Event.Detail = strings.Join(notes, "; ")
	return res
}

// usage reads the final result line of the session's stream, if any.
func (e Env) usage(stdoutPath string) model.Usage {
	f, err := os.Open(stdoutPath)
	if err != nil {
		return model.Usage{}
	}
	defer f.Close()
	sum := api.Collect(e.Adapter.ParseStream(f), nil)
	if sum.Result == nil {
		return model.Usage{}
	}
	r := sum.Result
	return model.Usage{Known: true, Input: r.Usage.InputTokens, Output: r.Usage.OutputTokens,
		CacheRead: r.Usage.CacheReadTokens, CacheWrite: r.Usage.CacheCreationTokens, Turns: r.Turns, CostUSD: r.CostUSD}
}
