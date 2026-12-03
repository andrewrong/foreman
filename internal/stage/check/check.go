// Package check runs the check stage of work steps (state-machine reconciler:
// running(check)): the session head is fetched into foremand's integration
// directory with the hardened fetch (D-045), exported to a throwaway checkout
// in the Run's directory, and the project's L0 commands run there. The result is an event value (MD-7).
package check

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/spec/model"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/session"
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
	// Routing is the failure routing of D-105 (issue log, baseline
	// comparison, main-branch failures); nil switches it off.
	Routing Routing
	// Mirror, if set, lets the stage bring the default branch into the head
	// before L0 (D-154, sync.go); nil leaves the head as it is.
	Mirror *session.Mirror
	// Gate scans the step's changes before they can be merged back (D-131 1):
	// P2, P3, P4 and the owner's terms list over every commit of the step.
	// Required: a zero Gate fails every check.
	Gate privguard.PushGate
	// L0Timeout is l0_budget.timeout (CF-12, D-195): the longest one L0 command
	// may run. A command over it is killed with its whole process group and the
	// check ends as infra "timed out". Zero means no limit (tests, and callers
	// without a project budget). Clock times it; nil is the real clock.
	L0Timeout time.Duration
	Clock     clock.Clock

	goList func(ctx context.Context, dir string, out, errOut io.Writer) (launch.Exit, error)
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
	// Profiles are the language profiles (D-135). When set, L0 runs the
	// commands of the profile of every language root the step changed
	// (Commands is then ignored: the caller folds the project's top-level l0
	// into Override["go"]); when nil, Commands run as they are, in the checkout root.
	Profiles []model.Profile
	// Override is the project's [profile.<lang>] tables, by language.
	Override map[string]model.ProfileOverride
	// Acceptance are the verify=test|command items run after L0 passes (D-238).
	Acceptance []AcceptanceItem
	// TestsFrom is the head the plan gate passed (D-249): the author's tests. A test
	// file the head changes against it fails the check, since the coder writes
	// production code only. Empty means no plan stage ran.
	TestsFrom string
}

// Run fetches and checks out the session head and runs every L0 command.
// It returns check_pass, or check_fail with the failing tests and the log
// tail, or infra when a command cannot be started or is killed.
func Run(ctx context.Context, env Env, r Request) (model.Event, error) {
	ev, err := run(ctx, env, r)
	if errors.Is(err, launch.ErrToolchain) { // D-151: only the owner can install or declare the tool
		// The error text rides in the reason: it becomes the hold ask and the log, and nothing else keeps it (D-183).
		err = model.NeedsAction("沙箱里缺少项目声明的工具链或 mise 配置不可用；请安装或在 mise.toml 里声明，foremand 不会自己安装。错误文本："+boundedErr(err), err)
	}
	return ev, err
}

func run(ctx context.Context, env Env, r Request) (model.Event, error) {
	ref := integrate.StepRefPrefix + "steps/" + r.StepID
	head, err := env.Integ.FetchFromSession(ctx, r.SessionRepo, r.SessionBranch, ref)
	if err != nil {
		return model.Event{}, fmt.Errorf("check: fetch session head: %w", err)
	}
	if ev, bad, err := forbidden(ctx, env, head); err != nil || bad {
		return ev, err
	}
	if ev, bad, err := privacy(ctx, env, r, head); err != nil || bad {
		return ev, err
	}
	if ev, bad, err := editedTests(ctx, env, r, head); err != nil || bad {
		return ev, err
	}
	checked := head
	head, conflict, err := syncBase(ctx, env, r, head)
	if err != nil || conflict != nil {
		if conflict != nil {
			return *conflict, nil
		}
		return model.Event{}, err
	}
	base, err := env.Integ.MergeBase(ctx, head) // D-167: what the pull request is compared with
	if err != nil {
		return model.Event{}, fmt.Errorf("check: base of the head: %w", err)
	}
	j := l0Job{RunID: r.RunID, RunDir: r.RunDir, Head: head, Base: base, Commands: r.Commands, FullOn: r.FullOn,
		Profiles: r.Profiles, Override: r.Override, Nice: true}
	if env.Routing != nil {
		j.OnEnv = func(is Issue) { is.Step = r.StepID; env.Routing.Issue(is) }
		j.Route = routeFailure(env, r, head)
	}
	ev, err := runL0(ctx, env, j)
	if err == nil && ev.Name == model.EventCheckPass && len(r.Acceptance) > 0 { // D-238
		ev, err = runAcceptance(ctx, env, j, r.Acceptance)
	}
	if err != nil {
		if tev, own := ownToolchainFailure(ctx, env, r, head, base, err); own { // D-183
			tev.Head = checked
			return tev, nil
		}
	}
	if ev.Head != "" {
		ev.Head = checked // the session head: the merge commit exists only in the integration directory
	}
	return ev, err
}

// l0Job is one execution of the L0 commands over a head of the integration
// directory; the check stage and the project health check (D-104) share it.
type l0Job struct {
	RunID, RunDir, Head string
	// Base is the default-branch commit the head is compared with (the pull
	// request base of CI): FOREMAN_BASE_SHA and {base_sha} in L0 commands (D-167).
	Base     string
	Commands [][]string
	FullOn   []string
	// Profiles and Override: see Request. With Profiles set, Commands is unused.
	Profiles []model.Profile
	Override map[string]model.ProfileOverride
	// All makes the affected-packages placeholder ./... without asking which
	// files changed (the health check has no diff).
	All bool
	// Files, when HaveFiles, are the changed files, instead of asking the
	// integration directory for the pull request's (the session's L0 script
	// knows them from its own checkout, D-222).
	Files     []string
	HaveFiles bool
	// Persistent says RunDir outlives the Run (the health check's, which keeps
	// its caches): the Run's short TMPDIR left by a killed attempt is cleared
	// before it starts, and what the warm cache already provides is pruned from
	// the directory when it ends, however it ends.
	Persistent bool
	// Nice runs every command at low priority.
	Nice bool
	// Log, if set, receives the raw output of the commands when runL0 returns
	// (acceptance reads the tests that ran from it, D-272).
	Log *string
	// Failed, if set, receives the argv of the command that failed.
	Failed *[]string
	// Failures, if set, receives the failing tests parsed from a failing go
	// test log (nil when the log cannot be attributed to named tests).
	Failures *[]PkgFailure
	// OnEnv, if set, is told of an environment-class failure (D-105 1).
	OnEnv func(Issue)
	// Route, if set, decides what a non-environment failure with named tests
	// means (D-105 3); an unhandled result keeps the original flow.
	Route func(ctx context.Context, fails []PkgFailure, out string) Routed
}

// changedFiles are the files the L0 plan treats as changed.
func (j l0Job) changedFiles(ctx context.Context, env Env) ([]string, error) {
	if j.HaveFiles {
		return j.Files, nil
	}
	return env.Integ.PRFiles(ctx, j.Head)
}

// sandboxFor exports head to <runDir>/<sub> and builds the sandbox policy over
// that checkout. The Run's short TMPDIR (D-102) is created if missing; it is
// removed by cleanup only when removeTmp (the stage that created it).
func sandboxFor(ctx context.Context, env Env, runID, runDir, sub, head string, removeTmp, withBase bool) (policy.Policy, func(), error) {
	noop := func() {}
	// L0 runs code written by the AI session, so it gets a throwaway checkout
	// inside the Run's own directory; the integration directory stays
	// denyWrite and foremand never runs git in the checkout afterwards.
	work := filepath.Join(runDir, sub)
	if err := os.RemoveAll(work); err != nil {
		return policy.Policy{}, noop, fmt.Errorf("check: clear %s checkout: %w", sub, err)
	}
	export := env.Integ.ExportCheckout
	if withBase {
		export = env.Integ.ExportWithBase
	}
	if err := export(ctx, head, work); err != nil {
		return policy.Policy{}, noop, fmt.Errorf("check: export checkout: %w", err)
	}
	in := env.Policy
	in.SessionRepo, in.RunTmp = work, runDir
	var err error
	// D-102: L0's TMPDIR is a short directory, removed when the stage ends
	// (best effort: the scheduler removes it again with the run directory and
	// the startup sweep catches what a crash left).
	if in.ShortTmp, err = launch.EnsureShortTmp(runID, runDir); err != nil {
		return policy.Policy{}, noop, fmt.Errorf("check: short TMPDIR: %w", err)
	}
	cleanup := noop
	if removeTmp {
		tmp := in.ShortTmp
		cleanup = func() { os.RemoveAll(tmp) }
	}
	if env.Toolchain != nil {
		tc, err := env.Toolchain.Toolchain(ctx, work) // D-085: the checkout's mise.toml
		if err != nil {
			cleanup()
			return policy.Policy{}, noop, err
		}
		in = in.WithToolchain(tc.Path, tc.Read)
	}
	pol, err := policy.New(in)
	if err != nil {
		cleanup()
		return policy.Policy{}, noop, err
	}
	return pol, cleanup, nil
}

// L0LogFile is the name of the L0 log inside the Run directory (D-108).
const L0LogFile = "l0.log"

// runL0 exports the head to a throwaway checkout inside the Run's directory
// and runs the L0 commands there under the sandbox policy.
func runL0(ctx context.Context, env Env, j l0Job) (model.Event, error) {
	head, r := j.Head, j
	if r.Persistent {
		// Nothing else uses this Run's TMPDIR: health checks of one directory run one at a time.
		_ = launch.RemoveShortTmp(r.RunID, r.RunDir)
	}
	pol, cleanup, err := sandboxFor(ctx, env, r.RunID, r.RunDir, "l0", head, true, false)
	defer cleanup()
	if err != nil {
		return model.Event{}, err
	}
	if r.Persistent {
		defer launch.PruneWarmCopies(pol)
	}
	var log bytes.Buffer
	if r.Log != nil {
		defer func() { *r.Log = log.String() }()
	}
	// D-108: the log is also written to the Run directory, so a failed Run's
	// evidence can be kept. It is redacted like the log tail (C-09).
	defer func() {
		if r.RunDir == "" {
			return
		}
		_ = os.WriteFile(filepath.Join(r.RunDir, L0LogFile), []byte(privguard.Redact(log.String())), 0o600)
	}()
	var steps []l0Step
	if len(r.Profiles) > 0 {
		steps, err = planLangSteps(ctx, env, pol, pol.SessionRepo(), r, &log)
	} else {
		steps, err = planLegacySteps(ctx, env, pol, r, &log)
	}
	if err != nil {
		return model.Event{}, err
	}
	steps = append(steps, projectWideSteps(r)...)
	for _, st := range steps {
		argv := conciseArgv(withBase(st.argv, r.Base))
		if st.dir != "." {
			fmt.Fprintf(&log, "$ (%s) %s\n", st.dir, strings.Join(argv, " "))
		} else {
			fmt.Fprintf(&log, "$ %s\n", strings.Join(argv, " "))
		}
		shown := argv
		if r.Failed != nil {
			*r.Failed = shown
		}
		// The project's CPU budget reaches L0 through the policy (GOMAXPROCS, CF-12).
		cctx, stop := commandContext(ctx, env)
		exit, err := env.Launcher.Run(cctx, pol, argv, launch.IO{Stdout: &log, Stderr: &log, Nice: r.Nice, Dir: st.dir, ExtraEnv: baseEnv(r.Base), SkipIfLinked: st.prepare})
		timedOut := ctx.Err() == nil && context.Cause(cctx) == context.DeadlineExceeded
		stop()
		switch {
		case timedOut: // D-195: the launcher killed the process group when cctx ended
			return model.Event{Name: model.EventInfra, Head: head, LogTail: logTail(privguard.Redact(log.String())),
				Detail: fmt.Sprintf("L0 command %q timed out after %s (l0_budget.timeout)", shown[0], env.L0Timeout)}, nil
		case err != nil:
			return model.Event{Name: model.EventInfra, Head: head, Detail: fmt.Sprintf("L0 command %q: %v", shown[0], err)}, nil
		case exit.Signaled:
			return model.Event{Name: model.EventInfra, Head: head, Detail: fmt.Sprintf("L0 command %q was killed", shown[0])}, nil
		case r.Nice && (exit.Code == 126 || exit.Code == 127):
			// nice(1) could not exec the command (not found, not executable): the
			// environment, not the change; without nice this is a start error.
			return model.Event{Name: model.EventInfra, Head: head, LogTail: logTail(privguard.Redact(log.String())),
				Detail: fmt.Sprintf("L0 command %q cannot be started (exit %d)", shown[0], exit.Code)}, nil
		case exit.Code != 0 && st.prepare:
			// Installing from the warmed store failed: the environment, not the change.
			return model.Event{Name: model.EventInfra, Head: head, LogTail: logTail(privguard.Redact(log.String())),
				Detail: fmt.Sprintf("L0 prepare %q failed in %s (dependency cache not warm?)", shown[0], st.dir)}, nil
		case exit.Code != 0:
			// The log comes from a session-controlled build: redact it before
			// anything is taken from it (C-09).
			ev, excused := failedCommand(ctx, r, shown, privguard.Redact(log.String()))
			if !excused {
				return ev, nil
			}
			log.Reset()
			fmt.Fprintf(&log, "$ %s\n# every failure also fails on the base; not caused by this change\n", strings.Join(shown, " "))
		}
	}
	return model.Event{Name: model.EventCheckPass, Head: head}, nil
}

// commandContext bounds one L0 command by Env.L0Timeout on the injected clock
// (D-195); the launcher kills the command's process group when it ends.
func commandContext(ctx context.Context, env Env) (context.Context, context.CancelFunc) {
	if env.L0Timeout <= 0 {
		return ctx, func() {}
	}
	clk := env.Clock
	if clk == nil {
		clk = clock.Real()
	}
	return clock.WithTimeout(ctx, clk, env.L0Timeout)
}

// failedCommand turns the failure of an L0 command into its event (D-105): an
// environment-class log is infra; failing go tests are compared with the base
// when the stage has a Route, which can excuse the command (excused is true
// and the event is empty: the stage goes on with the next command).
func failedCommand(ctx context.Context, j l0Job, shown []string, out string) (ev model.Event, excused bool) {
	if sig := EnvSignature(out); sig != "" {
		if j.OnEnv != nil {
			j.OnEnv(Issue{Head: j.Head, Signature: sig, Command: shown, Log: logTail(out)})
		}
		return model.Event{Name: model.EventInfra, Head: j.Head, LogTail: logTail(out),
			Detail: EnvDetailPrefix + sig + " in " + strings.Join(shown, " ")}, false
	}
	fails := ParseGoFailures(out)
	if j.Failures != nil {
		*j.Failures = fails
	}
	if j.Route != nil && fails != nil {
		if rt := j.Route(ctx, fails, out); rt.Handled {
			if len(rt.New) == 0 {
				return model.Event{}, true
			}
			return model.Event{Name: model.EventCheckFail, Head: j.Head, FailingTests: rt.New, LogTail: logTail(rt.Note + out)}, false
		}
	}
	// The command comes first: a failure that is not a go test names no test, and
	// the coder must still learn which gate failed (D-242).
	return model.Event{Name: model.EventCheckFail, Head: j.Head, FailingTests: ctxmd.FailingTests(out), LogTail: logTail("command: " + strings.Join(shown, " ") + "\n" + out)}, false
}

// privacy is the check-stage scan of D-131 1: the step's commits since the
// squash base go through the same gate as a push. A finding is check_fail (the
// coder fixes it before merge-back); a scan that cannot run is an error.
func privacy(ctx context.Context, env Env, r Request, head string) (model.Event, bool, error) {
	reqID := strings.TrimPrefix(r.SessionBranch, "foreman/")
	base, err := env.Integ.StepBase(ctx, reqID, integrate.StepRefPrefix+"steps/"+r.StepID)
	if err != nil {
		return model.Event{}, false, fmt.Errorf("check: privacy scan base: %w", err)
	}
	err = env.Gate.Check(ctx, env.Integ.Path, base, head)
	var refused *privguard.Refusal
	switch {
	case err == nil:
		return model.Event{}, false, nil
	case errors.As(err, &refused):
		return model.Event{Name: model.EventCheckFail, Head: head, FailingTests: []string{"privguard"},
			LogTail: refused.Report("step")}, true, nil
	}
	return model.Event{}, false, fmt.Errorf("check: privacy scan: %w", err)
}

// forbidden is check:forbidden-paths: a head whose real diff against the
// default branch touches a forbidden path fails the check at once, before any
// L0 command runs, and says what to do instead (G-05).
// editedTests is the D-249 rule: the coder does not change the tests the author
// wrote. It lists the test files whose content differs between the plan head and
// the head and fails the check naming them and the way out, before any command.
func editedTests(ctx context.Context, env Env, r Request, head string) (model.Event, bool, error) {
	if r.TestsFrom == "" {
		return model.Event{}, false, nil
	}
	files, err := env.Integ.FilesBetween(ctx, r.TestsFrom, head)
	if err != nil {
		return model.Event{}, false, fmt.Errorf("check: list files changed since the plan: %w", err)
	}
	var tests []string
	for _, f := range files {
		if IsTestFile(f) {
			tests = append(tests, f)
		}
	}
	if len(tests) == 0 {
		return model.Event{}, false, nil
	}
	return model.Event{Name: model.EventCheckFail, Head: head, FailingTests: []string{"test-files-edited"},
		LogTail: "test-files-edited: you changed test files the author wrote: " + strings.Join(tests, ", ") +
			"\nThe tests are not yours to change. Revert these files to the state before your commits; if a test cannot be " +
			"satisfied, report status \"objection\" with a note naming the test and why, and commit no production code for it."}, true, nil
}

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
