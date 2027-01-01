package check

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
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

// sessionSteps are the planned steps as a coder session runs them: a whole test
// suite is never run there, the tests related to the change run in its place
// and the check stage runs the suite (D-731).
func sessionSteps(ctx context.Context, req ScriptRequest, changed []string, steps []l0Step, out io.Writer) []l0Step {
	files, err := launch.TreeFiles(req.Repo)
	if err != nil {
		fmt.Fprintln(out, "L0: list checkout:", err)
	}
	var kept []l0Step
	seen := map[string]bool{}
	for _, st := range steps {
		dir := filepath.Join(req.Repo, st.dir)
		cmds, dropped := [][]string{st.argv}, false
		if !st.prepare {
			cmds, dropped = suite.Session(st.argv, suite.Input{Files: suite.Under(files, filepath.ToSlash(st.dir)), Changed: suite.Under(changed, filepath.ToSlash(st.dir)),
				Share: os.Getenv("FOREMAN_CPU_SHARE"), Scratch: req.RunDir,
				Read: func(p string) ([]byte, error) {
					if !filepath.IsAbs(p) {
						p = filepath.Join(dir, p)
					}
					return os.ReadFile(p)
				},
				Run: func(argv []string) ([]byte, error) {
					cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
					cmd.Dir = dir
					return cmd.Output()
				}})
		}
		if dropped {
			fmt.Fprintf(out, "# whole suite left to the check stage (D-731): %s\n", strings.Join(st.argv, " "))
		}
		for _, argv := range cmds {
			if key := st.dir + "\x00" + strings.Join(argv, "\x00"); !seen[key] {
				seen[key] = true
				next := st
				next.argv = argv
				kept = append(kept, next)
			}
		}
	}
	return kept
}
