package check

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/spec/suite"
)

// toolRecorder keeps what the checkout's tools resolved to: part of a suite's
// identity (D-731).
type toolRecorder struct {
	src launch.ToolchainSource
	got *string
}

func (t toolRecorder) Toolchain(ctx context.Context, dir string) (launch.Toolchain, error) {
	tc, err := t.src.Toolchain(ctx, dir)
	*t.got = fmt.Sprint(tc.Path, tc.Env)
	return tc, err
}

// suiteRun applies the daemon's suite records to one L0 run (D-731).
type suiteRun struct {
	step   suite.Step
	reused []string
	ci     *suite.CI
	seen   map[string]bool
}

// recordTools is env's toolchain source, noting what it resolves to.
func (s *suiteRun) recordTools(env Env) launch.ToolchainSource {
	if env.Suites == nil || env.Toolchain == nil {
		return env.Toolchain
	}
	return toolRecorder{env.Toolchain, &s.step.Tools}
}

// begin notes the tree and files the run's commands see.
func (s *suiteRun) begin(ctx context.Context, env Env, head, checkout string) {
	if env.Suites == nil {
		return
	}
	s.step.Tree, _ = env.Integ.Tree(ctx, head) // empty: nothing is reused
	s.step.Files, _ = launch.TreeFiles(checkout)
}

// enter is suite.Step.Enter for a planned command (a prepare or probe step is
// never a suite): skip says an earlier pass stands, otherwise done takes the
// command's outcome.
func (s *suiteRun) enter(ctx context.Context, env Env, st l0Step, argv []string, log io.Writer) (skip bool, done func(launch.Exit, error, bool), err error) {
	done = func(launch.Exit, error, bool) {}
	if env.Suites == nil || st.prepare || st.probe {
		return false, done, nil
	}
	s.step.Dir, s.step.Argv = filepath.ToSlash(st.dir), argv
	by, outcome, err := s.step.Enter(ctx, env.Suites, log)
	if err != nil {
		return false, done, fmt.Errorf("check: %w", err)
	}
	if by != "" {
		s.reused = append(s.reused, by)
		return true, done, nil
	}
	return false, func(exit launch.Exit, runErr error, timedOut bool) {
		outcome(runErr == nil && !timedOut && !exit.Signaled && exit.Code == 0, exit.Code != 0)
	}, nil
}

// input is how the related tests of a suite in dir of the checkout are chosen.
func input(repo, dir, runDir string, files, changed []string, run func([]string) ([]byte, error)) suite.Input {
	return suite.Input{Files: suite.Under(files, dir), Changed: suite.Under(changed, dir), Share: os.Getenv("FOREMAN_CPU_SHARE"), Scratch: runDir,
		Read: func(p string) ([]byte, error) {
			if !filepath.IsAbs(p) {
				p = filepath.Join(repo, dir, p)
			}
			return os.ReadFile(p)
		},
		Run: run}
}

// sessionSteps are the planned steps as a coder session runs them: a whole test
// suite is never run there, the tests related to the change run in its place
// and the check stage or CI runs the suite (D-731, D-732).
func sessionSteps(ctx context.Context, req ScriptRequest, changed []string, steps []l0Step, out io.Writer) (kept []l0Step) {
	files, err := launch.TreeFiles(req.Repo)
	if err != nil {
		fmt.Fprintln(out, "L0: list checkout:", err)
	}
	changed = append(changed, suite.Forced(req.Forced, files, func(p string) ([]byte, error) { return os.ReadFile(filepath.Join(req.Repo, p)) })...)
	seen := map[string]bool{}
	for _, st := range steps {
		cmds, dropped := [][]string{st.argv}, false
		if !st.prepare {
			cmds, dropped = suite.Session(st.argv, input(req.Repo, filepath.ToSlash(st.dir), req.RunDir, files, changed, func(argv []string) ([]byte, error) {
				cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
				cmd.Dir = filepath.Join(req.Repo, st.dir)
				return cmd.Output()
			}))
		}
		if dropped {
			fmt.Fprintf(out, "# whole suite left to the check stage (D-731): %s\n", strings.Join(st.argv, " "))
		}
		kept = appendNew(kept, seen, st, cmds)
	}
	return kept
}

// appendNew adds st once for each of cmds not planned before.
func appendNew(kept []l0Step, seen map[string]bool, st l0Step, cmds [][]string) []l0Step {
	for _, argv := range cmds {
		if key := st.dir + "\x00" + strings.Join(argv, "\x00"); !seen[key] {
			seen[key] = true
			next := st
			next.argv = argv
			kept = append(kept, next)
		}
	}
	return kept
}

// leaveToCI replaces a step whose suite CI proves for this head by its related
// tests (D-732) and first records the jobs that must then succeed.
func (s *suiteRun) leaveToCI(ctx context.Context, env Env, j l0Job, pol policy.Policy, st l0Step, log io.Writer) (next []l0Step, ok bool, err error) {
	if j.Left == nil || env.Mirror == nil || env.Suites == nil || st.prepare || st.probe || st.related {
		return nil, false, nil
	}
	var changed []string
	if !j.All {
		if changed, err = j.changedFiles(ctx, env); err != nil {
			return nil, false, err
		}
	}
	if s.ci == nil {
		workflows, err := env.Mirror.WorkflowFiles(ctx)
		if err != nil {
			return nil, false, fmt.Errorf("check: read workflows: %w", err)
		}
		if slices.ContainsFunc(changed, func(f string) bool { return strings.HasPrefix(f, ".github/") }) {
			workflows = nil // the requirement changes what would prove it
		}
		s.ci, s.seen = new(suite.Prove(workflows)), map[string]bool{}
	}
	dir := filepath.ToSlash(st.dir)
	jobs, why := s.ci.Cover(dir, st.argv, suite.Under(s.step.Files, dir), changed)
	if why != "" {
		j.Left.Unproven = append(j.Left.Unproven, why)
	}
	if len(jobs) == 0 {
		return nil, false, nil
	}
	if j.ReqKey != "" {
		if err := env.Suites.Need(ctx, j.ReqKey, jobs); err != nil {
			return nil, false, fmt.Errorf("check: %w", err)
		}
	}
	j.Left.Jobs = append(j.Left.Jobs, jobs...)
	fmt.Fprintf(log, "# whole suite left to CI job(s) %s (D-732): %s\n", strings.Join(jobs, ", "), strings.Join(st.argv, " "))
	cmds, _ := suite.Session(st.argv, input(pol.SessionRepo(), dir, j.RunDir, s.step.Files, changed, func(argv []string) ([]byte, error) {
		var out bytes.Buffer
		exit, err := env.Launcher.RunRecorded(ctx, j.RunDir, pol, argv, launch.IO{Stdout: &out, Stderr: io.Discard, Nice: j.Nice, Dir: st.dir})
		if err == nil && exit.Code != 0 {
			err = fmt.Errorf("exit %d", exit.Code)
		}
		return out.Bytes(), err
	}))
	st.related = true
	return appendNew(nil, s.seen, st, cmds), true, nil
}
