// Package check runs the check stage of work steps (state-machine reconciler:
// running(check)): the session head is fetched into foremand's integration
// directory with the hardened fetch (D-045), exported to a throwaway checkout
// in the Run's directory, and the project's L0 commands run there. The result is an event value (MD-7).
package check

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/spec/model"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
)

// Log limits of a kind=check finding: PF-CTX renders at most 80 lines and
// the findings table caps log_tail at 8000 characters.
const (
	MaxLogLines = 80
	MaxLogBytes = 8000
)

// Env is what the stage needs besides the request.
type Env struct {
	Integ *integrate.Dir
	// Launcher runs the L0 commands: with srt they run inside the sandbox
	// (the throwaway checkout <RunDir>/l0 is the working directory); pass-through
	// only in tests.
	Launcher launch.Launcher
	// Policy carries the run-independent sandbox inputs (Path, DenyWrite,
	// hosts ...); SessionRepo (the l0 checkout) and RunTmp are set
	// per Run.
	Policy policy.Inputs
	// Toolchain resolves the tools the checkout declares in mise.toml
	// (D-085); nil means system tools only.
	Toolchain launch.ToolchainSource
	// Forbidden are the path globs no step may touch (check:forbidden-paths,
	// D-063); nil means DefaultForbidden.
	Forbidden []string
}

// DefaultForbidden is guardrail G-05: the PAT has no workflows permission
// (ACR-22), so a change under .github/** could never be pushed.
func DefaultForbidden() []string {
	return []string{".github/**"}
}

// Request is one check Run.
type Request struct {
	RunID, StepID string
	SessionRepo   string
	SessionBranch string     // foreman/<req id> in the session repo
	RunDir        string     // the Run's TMPDIR
	Commands      [][]string // L0 commands, argv form; the first failure stops the stage
	// FullOn is the project's l0_full_on: a changed file matching one of these
	// globs makes AffectedPlaceholder expand to ./... (D-100 ②).
	FullOn []string
}

// Run fetches and checks out the session head and runs every L0 command.
// It returns check_pass, or check_fail with the failing tests and the log
// tail, or infra when a command cannot be started or is killed.
func Run(ctx context.Context, env Env, r Request) (model.Event, error) {
	ref := integrate.StepRefPrefix + "steps/" + r.StepID
	head, err := env.Integ.FetchFromSession(ctx, r.SessionRepo, r.SessionBranch, ref)
	if err != nil {
		return model.Event{}, fmt.Errorf("check: fetch session head: %w", err)
	}
	if ev, bad, err := forbidden(ctx, env, head); err != nil || bad {
		return ev, err
	}
	return runL0(ctx, env, l0Job{RunID: r.RunID, RunDir: r.RunDir, Head: head, Commands: r.Commands, FullOn: r.FullOn})
}

// l0Job is one execution of the L0 commands over a head of the integration
// directory; the check stage and the project health check (D-104) share it.
type l0Job struct {
	RunID, RunDir, Head string
	Commands            [][]string
	FullOn              []string
	// All makes the affected-packages placeholder ./... without asking which
	// files changed (the health check has no diff).
	All bool
	// Nice runs every command at low priority.
	Nice bool
	// Failed, if set, receives the argv of the command that failed.
	Failed *[]string
}

// niceArgv is argv under nice(1), the health check's low priority (D-104).
func niceArgv(argv []string) []string {
	return append([]string{"/usr/bin/nice", "-n", "10"}, argv...)
}

// runL0 exports the head to a throwaway checkout inside the Run's directory
// and runs the L0 commands there under the sandbox policy.
func runL0(ctx context.Context, env Env, j l0Job) (model.Event, error) {
	head, r := j.Head, j
	// L0 runs code written by the AI session, so it gets a throwaway checkout
	// inside the Run's own directory; the integration directory stays
	// denyWrite and foremand never runs git in the checkout afterwards.
	work := filepath.Join(r.RunDir, "l0")
	if err := os.RemoveAll(work); err != nil {
		return model.Event{}, fmt.Errorf("check: clear l0 checkout: %w", err)
	}
	if err := env.Integ.ExportCheckout(ctx, head, work); err != nil {
		return model.Event{}, fmt.Errorf("check: export checkout: %w", err)
	}
	in := env.Policy
	in.SessionRepo, in.RunTmp = work, r.RunDir
	var err error
	// D-102: L0's TMPDIR is a short directory, removed when the stage ends
	// (best effort: the scheduler removes it again with the run directory and
	// the startup sweep catches what a crash left).
	if in.ShortTmp, err = launch.EnsureShortTmp(r.RunID, r.RunDir); err != nil {
		return model.Event{}, fmt.Errorf("check: short TMPDIR: %w", err)
	}
	defer os.RemoveAll(in.ShortTmp)
	if env.Toolchain != nil {
		tc, err := env.Toolchain.Toolchain(ctx, work) // D-085: the checkout's mise.toml
		if err != nil {
			return model.Event{}, err
		}
		in = in.WithToolchain(tc.Path, tc.Read)
	}
	pol, err := policy.New(in)
	if err != nil {
		return model.Event{}, err
	}
	var log bytes.Buffer
	var affected []string
	if hasPlaceholder(r.Commands) && r.All {
		affected = []string{allPackages}
		fmt.Fprintf(&log, "# l0: whole project\n")
	} else if hasPlaceholder(r.Commands) {
		files, err := env.Integ.PRFiles(ctx, head)
		if err != nil {
			return model.Event{}, fmt.Errorf("check: list changed files: %w", err)
		}
		var note string
		affected, note = resolveAffected(ctx, env, pol, files, r.FullOn)
		fmt.Fprintf(&log, "# l0: %s\n", note)
	}
	for _, argv := range r.Commands {
		if hasPlaceholder([][]string{argv}) {
			if len(affected) == 0 {
				fmt.Fprintf(&log, "$ %s\n# skipped: no affected Go packages\n", strings.Join(argv, " "))
				continue
			}
			argv = expand(argv, affected)
		}
		fmt.Fprintf(&log, "$ %s\n", strings.Join(argv, " "))
		shown := argv
		if r.Nice {
			argv = niceArgv(argv)
		}
		if r.Failed != nil {
			*r.Failed = shown
		}
		exit, err := env.Launcher.Run(ctx, pol, argv, launch.IO{Stdout: &log, Stderr: &log})
		switch {
		case err != nil:
			return model.Event{Name: model.EventInfra, Head: head, Detail: fmt.Sprintf("L0 command %q: %v", shown[0], err)}, nil
		case exit.Signaled:
			return model.Event{Name: model.EventInfra, Head: head, Detail: fmt.Sprintf("L0 command %q was killed", shown[0])}, nil
		case exit.Code != 0:
			// The log comes from a session-controlled build: redact it before
			// anything is taken from it (C-09).
			out := privguard.Redact(log.String())
			return model.Event{Name: model.EventCheckFail, Head: head, FailingTests: ctxmd.FailingTests(out),
				LogTail: logTail(out)}, nil
		}
	}
	return model.Event{Name: model.EventCheckPass, Head: head}, nil
}

// forbidden is check:forbidden-paths: a head whose real diff against the
// default branch touches a forbidden path fails the check at once, before any
// L0 command runs, and says what to do instead (G-05).
func forbidden(ctx context.Context, env Env, head string) (model.Event, bool, error) {
	globs := env.Forbidden
	if globs == nil {
		globs = DefaultForbidden()
	}
	files, err := env.Integ.PRFiles(ctx, head)
	if err != nil {
		return model.Event{}, false, fmt.Errorf("check: list changed files: %w", err)
	}
	var rules []model.Guardrail
	for _, g := range globs {
		rules = append(rules, model.Guardrail{ID: g, Glob: g})
	}
	hits := model.Hits(rules, files)
	if len(hits) == 0 {
		return model.Event{}, false, nil
	}
	return model.Event{Name: model.EventCheckFail, Head: head, FailingTests: []string{"forbidden-paths"},
		LogTail: "forbidden-paths: the diff touches " + strings.Join(hits, ", ") +
			"\nThese paths cannot be changed by foreman (no workflows permission). Revert the change and " +
			"write a discovery describing it for the owner."}, true, nil
}
