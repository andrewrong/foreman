package check

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/suite"
)

// Health is the verdict of one project health check (D-104).
type Health struct {
	OK bool
	// Head is the commit that was checked.
	Head string
	// Command is the L0 command that failed (argv, placeholders expanded away
	// as ./...); empty when OK or when no command could be told apart.
	Command []string
	// Detail is the infra reason or empty.
	Detail string
	// LogTail is the head and tail of the failing log (redacted, bounded).
	LogTail string
	// Env is true for an environment-class failure (D-105 1) or a command that
	// could not run: only these close the project's code gate. A failure of
	// the project's own tests leaves it open.
	Env bool
	// TimedOut is l0_budget.timeout when the command was cut at it, and Killed
	// says a signal ended it: neither is evidence about the machine (D-694).
	TimedOut time.Duration
	Killed   bool
	// EnvSig is the environment signature behind Env (D-320); "" when the
	// verdict is not environment-class or has none.
	EnvSig string
	// Failing are the failing tests per package when the log names them all
	// (D-105 2); nil otherwise.
	Failing []PkgFailure
	// Left and Reduced (CI has no verdict on Head yet) are D-732's.
	Left    suite.Left
	Reduced bool
	// Uncapped is D-735's: see l0Job.
	Uncapped string
}

// HealthRequest is one health check Run.
type HealthRequest struct {
	RunID string
	// Head is a commit of the integration directory (already synced from the
	// mirror) to check out clean.
	Head     string
	RunDir   string
	Commands [][]string
	// Profiles and Override: see Request; every root is checked (D-135).
	Profiles []model.Profile
	Override map[string]model.ProfileOverride
	// Probe adds the toolchain version probes (D-384); the project health
	// check sets it, the per-language base run and the try run do not.
	Probe bool
	// Left, if set, lets CI run the whole suites it proves (D-732).
	Left *suite.Left
}

// RunHealth runs the project's L0 commands on the clean checkout of Head in
// the check stage's own sandbox policy (env), at low priority, with
// {affected_go_packages} meaning ./... (D-104 ①). A failing command, or one
// that cannot be started, is an unhealthy verdict; an error means the check
// could not be made at all and says nothing about the project.
func RunHealth(ctx context.Context, env Env, r HealthRequest) (Health, error) {
	env = env.withScanner()
	defer launch.HoldTmp(r.RunDir)() // the tmp sweep leaves a running check alone (D-629)
	var failed []string
	var failing []PkgFailure
	var envSig string
	var timedOut time.Duration
	var uncapped string
	var killed bool
	ev, err := runL0(ctx, env, l0Job{Left: r.Left, RunID: r.RunID, RunDir: r.RunDir, Head: r.Head, Base: r.Head, Commands: r.Commands,
		Profiles: r.Profiles, Override: r.Override, All: true, Probe: r.Probe, Persistent: true, Nice: true, Failed: &failed, Failures: &failing, Uncapped: &uncapped,
		OnEnv: func(i Issue) { envSig = i.Signature },
		Cut:   func(limit time.Duration) { timedOut, killed = limit, limit == 0 }})
	// The run directory keeps the warm caches and l0.log for the next run; the
	// checkout is only a copy of Head and is not left behind.
	_ = os.RemoveAll(filepath.Join(r.RunDir, "l0"))
	if err != nil {
		return Health{}, err
	}
	h := Health{Head: r.Head, Detail: ev.Detail, LogTail: ev.LogTail, Uncapped: uncapped}
	switch ev.Name {
	case model.EventCheckPass:
		h.OK = true
	default:
		h.Command = failed
		h.Env = ev.Name == model.EventInfra
		h.Failing = failing
		h.EnvSig = envSig
		h.TimedOut, h.Killed = timedOut, killed
	}
	return h, nil
}
