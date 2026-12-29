package check

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

// Issue is an environment-class failure (D-105 1), for the foreman issue log.
type Issue struct {
	Step      string // step id; empty for a health check
	Head      string
	Signature string
	Command   []string
	Log       string // bounded, redacted
}

// MainFailure is a set of failing tests that also fail on the base of a
// step (D-105 3): the default branch itself is broken.
type MainFailure struct {
	Step     string
	Base     string
	Failures []PkgFailure
}

// Routing is what the stage needs from the application to route a failure
// to its handler (D-105). The stage never writes files or submits anything
// itself.
type Routing interface {
	// Issue records an environment-class failure of a step.
	Issue(Issue)
	// BaseHealthy reports whether the project's health record says that sha
	// passed its own L0 today.
	BaseHealthy(sha string) bool
	// MainFailed records tests that fail on the base; the step is excused for
	// them.
	MainFailed(f MainFailure)
}

// Routed is the outcome of the baseline comparison. When Handled is false the
// failure is treated as the change's (the original flow).
type Routed struct {
	Handled bool
	// New are the failing tests that pass on the base; empty means every
	// failure is on the base too and the step does not fail.
	New  []string
	Note string // lines put before the log of a check_fail
}

// routeFailure is l0Job.Route of a check Run (D-105 3): compare a go test
// failure with the commit the change branched from, and only for the failing
// tests (-run, under nice, in the same sandbox).
func routeFailure(env Env, r Request, head string) func(context.Context, []string, []PkgFailure, string) Routed {
	return func(ctx context.Context, cmd []string, fails []PkgFailure, out string) Routed {
		base, err := env.Integ.MergeBase(ctx, head)
		if err != nil || env.Routing.BaseHealthy(base) {
			return Routed{}
		}
		onBase, ok := rerunOnBase(ctx, env, r, base, cmd, fails)
		if !ok || len(onBase) == 0 {
			return Routed{}
		}
		env.Routing.MainFailed(MainFailure{Step: r.StepID, Base: base, Failures: onBase})
		rest := subtract(fails, onBase)
		note := fmt.Sprintf("# also failing on the base %s, not caused by this change: %s\n", base[:min(12, len(base))],
			strings.Join(failureNames(onBase), ", "))
		return Routed{Handled: true, New: failureNames(rest), Note: note}
	}
}

// rerunOnBase runs only the failing tests on a checkout of base and returns
// those that fail there as well. It builds with the -tags of cmd, the command
// that failed (D-355). ok is false when no such comparison could be made (the
// base cannot be checked out, the run is killed, hits an environment failure or
// its output cannot be attributed to named tests).
func rerunOnBase(ctx context.Context, env Env, r Request, base string, cmd []string, fails []PkgFailure) ([]PkgFailure, bool) {
	pol, cleanup, err := sandboxFor(ctx, env, r.RunID, r.RunDir, "base", base, false, false)
	defer cleanup()
	if err != nil {
		return nil, false
	}
	var tests, pkgs []string
	for _, f := range fails {
		pkgs = append(pkgs, f.Pkg)
		for _, t := range f.Tests {
			if !slices.Contains(tests, t) {
				tests = append(tests, t)
			}
		}
	}
	slices.Sort(tests)
	argv := append(append([]string{"go", "test"}, tagFlags(cmd)...), "-run", RunPattern(tests))
	argv = append(argv, pkgs...)
	var log bytes.Buffer
	exit, err := env.Launcher.Run(ctx, pol, argv, launch.IO{Stdout: &log, Stderr: &log, Nice: true})
	switch {
	case err != nil || exit.Signaled:
		return nil, false
	case exit.Code == 0:
		return nil, true
	}
	out := env.redact(log.String())
	if EnvSignature(out) != "" {
		return nil, false
	}
	got := ParseGoFailures(out)
	if got == nil {
		return nil, false
	}
	// Only what failed on the change as well counts: -run may select a
	// same-named test of another package.
	var both []PkgFailure
	for _, g := range got {
		for _, f := range fails {
			if f.Pkg != g.Pkg {
				continue
			}
			var common []string
			for _, t := range g.Tests {
				if slices.Contains(f.Tests, t) {
					common = append(common, t)
				}
			}
			if len(common) > 0 {
				both = append(both, PkgFailure{Pkg: g.Pkg, Tests: common})
			}
		}
	}
	return both, true
}

// tagFlags is the -tags flag of a go command, or nil. It reads the words of
// every argument, so `sh -c "go test -tags x ./..."` counts; the last one wins,
// as for go itself. Tags set inside a script file are not visible.
func tagFlags(cmd []string) []string {
	words := strings.Fields(strings.Join(cmd, " "))
	tags := ""
	for i, w := range words {
		name, value, joined := strings.Cut(strings.TrimLeft(w, `"'`), "=")
		if name != "-tags" && name != "--tags" {
			continue
		}
		if !joined && i+1 < len(words) {
			value = words[i+1]
		}
		tags = strings.Trim(value, `"';`)
	}
	if tags == "" {
		return nil
	}
	return []string{"-tags=" + tags}
}

// goTestOnly reports whether cmd runs `go test` and nothing else (D-683): only
// then can go failures the base has too explain the whole failure. It looks
// through env, mise exec, foreman cpu, nice and a shell -c script of one
// simple command; anything it cannot read is not go test only.
func goTestOnly(cmd []string) bool {
	for len(cmd) > 1 {
		switch name := filepath.Base(cmd[0]); {
		case name == "go":
			return cmd[1] == "test"
		case name == "env" || strings.Contains(cmd[0], "="): // VAR=value words
			cmd = cmd[1:]
		case name == "nice" && cmd[1] == "-n" && len(cmd) > 2:
			cmd = cmd[3:]
		case name == "nice":
			cmd = cmd[1:]
		case name == "mise" && (cmd[1] == "exec" || cmd[1] == "x"), name == "foreman" && cmd[1] == "cpu":
			i := slices.Index(cmd, "--")
			if i < 0 {
				return false
			}
			cmd = cmd[i+1:]
		case (name == "sh" || name == "bash" || name == "zsh") && cmd[1] == "-c" && len(cmd) > 2:
			script := strings.TrimSpace(cmd[2])
			if strings.ContainsAny(script, ";&|`\n") || strings.Contains(script, "$(") || strings.Contains(script, "<(") {
				return false
			}
			cmd = strings.Fields(script)
		default:
			return false
		}
	}
	return false
}

// subtract is a without the tests of b.
func subtract(a, b []PkgFailure) []PkgFailure {
	var out []PkgFailure
	for _, f := range a {
		var rest []string
		for _, t := range f.Tests {
			skip := false
			for _, g := range b {
				if g.Pkg == f.Pkg && slices.Contains(g.Tests, t) {
					skip = true
				}
			}
			if !skip {
				rest = append(rest, t)
			}
		}
		if len(rest) > 0 {
			out = append(out, PkgFailure{Pkg: f.Pkg, Tests: rest})
		}
	}
	return out
}
