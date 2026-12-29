package failure

import (
	"context"
	"fmt"
	"strings"

	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// Failure routing (D-105): who handles which kind of failure. The check stage
// and the health check only classify; this file is where the handlers are: the
// foreman issue log, for environment failures and for tests that fail on the
// default branch too.

// fitList is head + items joined + tail within max runes (the limits of E-SPEC.goal
// and E-STEP.goal); items that do not fit are replaced by a count, the full list
// stays in the acceptance.
func fitList(head string, items []string, tail string, max int) string {
	const more = " ... and 999 more (see A1)" // reserve
	n := len([]rune(head + tail + more))
	var kept []string
	for _, it := range items {
		if n+len([]rune(it))+2 > max {
			break
		}
		kept = append(kept, it)
		n += len([]rune(it)) + 2
	}
	out := head + strings.Join(kept, "; ")
	if len(kept) < len(items) {
		out += fmt.Sprintf(" ... and %d more (see A1)", len(items)-len(kept))
	}
	return out + tail
}

// Routing is stagecheck.Routing of one project.
type Routing struct {
	Project string
	// Healthy says whether sha is a head the health check passed; nil: never.
	Healthy func(sha string) bool
	Issues  *IssueLog
	// Broken leaves the window note of tests failing on the base (D-682).
	Broken *BrokenBase
	// OnEnv is told of every environment-class failure (D-110 1); nil in tests.
	OnEnv func()
}

func (r Routing) Issue(is stagecheck.Issue) {
	if r.OnEnv != nil {
		r.OnEnv()
	}
	_ = r.Issues.Add(IssueEntry{Project: r.Project, Where: is.Step, Class: ClassEnv, Command: strings.Join(is.Command, " "),
		Head: is.Head, Reason: is.Signature, Log: LogLines(is.Log)})
}

func (r Routing) BaseHealthy(sha string) bool { return r.Healthy != nil && r.Healthy(sha) }

// MainFailed records tests a step is excused for because they fail on its
// base too. Nothing is submitted for them (D-676): `foreman status` shows the
// entry and the project's requirement window gets a note (D-682).
func (r Routing) MainFailed(f stagecheck.MainFailure) {
	r.Broken.Failed(context.Background(), f.Base, f.Failures)
	_ = r.Issues.Add(IssueEntry{Project: r.Project, Where: f.Step, Class: ClassBaseline, Command: failingTests(f.Failures), Head: f.Base})
}

// failingTests names the failing tests by package, for `foreman status`.
func failingTests(fs []stagecheck.PkgFailure) string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = f.Pkg + ": " + strings.Join(f.Tests, ", ")
	}
	return strings.Join(out, "; ")
}

// LogfOr is logf, or a function that drops everything when logf is nil.
func LogfOr(logf func(string, ...any)) func(string, ...any) {
	if logf == nil {
		return func(string, ...any) {}
	}
	return logf
}
