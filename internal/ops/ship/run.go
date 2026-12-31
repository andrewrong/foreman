package ship

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/ops"
)

// Exit codes of "foreman ship" (D-267).
const (
	specDecisions = "spec/decisions.yaml"
	specTests     = "spec/tests.yaml"

	ExitOK           = 0
	ExitPrecondition = 2
	ExitConflict     = 10
	ExitGate         = 11
	ExitCI           = 20
	ExitDeploy       = 30
	ExitAfterPush    = 32  // interrupted after dev was pushed: nothing is rolled back
	ExitInterrupted  = 130 // interrupted before the push: dev restored to BASE
)

// Branch is one task branch with the merge base it had before merging.
type Branch struct {
	Name, MergeBase string
	NoDeadcode      bool // --no-deadcode <branch>: its new dead funcs do not block
	NoAdvisor       bool // --no-advisor <branch>: it is not sent to the advisor
}

// GateInput is what the gates need to know about this run.
type GateInput struct {
	Base     string
	Branches []Branch
	Skip     map[string]bool
}

// Gates are the local quality gates. Fast runs before CI starts, Slow beside it.
type Gates interface {
	// Red is the test-first check of one branch, run before it is merged.
	Red(ctx context.Context, b Branch) error
	Fast(ctx context.Context, in GateInput) error
	Slow(ctx context.Context, in GateInput) error
	// SetDir points the gates at the private worktree a run works in.
	SetDir(dir string)
}

// SpecTools regenerate and lint the generated spec files.
type SpecTools interface {
	Regenerate(ctx context.Context) error
	Lint(ctx context.Context) error
	SetDir(dir string)
}

// Current is the live deployment of one service as it reports it.
type Current struct {
	Service string
	SHA     string
	Healthy bool
	Detail  string
}

// Deployer deploys the pushed dev branch and reports what is live. It is
// implemented by cmd/foreman (ops may not import the keeper). Deploy is one
// request for every service built from the same repository and ref as foreman
// (D-498); Current reports each of them.
type Deployer interface {
	Deploy(ctx context.Context) error
	Current(ctx context.Context) ([]Current, error)
}

// Config is the flag and [ship] configuration of one run.
type Config struct {
	Remote, Dev, CIBranch string
	CIPoll, CITimeout     time.Duration
	VerifyTimeout         time.Duration
	Branches, Skip        []string
	NoDeadcode, NoAdvisor []string                                                 // per-branch gate skips (--no-deadcode, --no-advisor)
	CleanupCmd            []string                                                 // extra worktree sweep command run after a successful ship; empty: off
	Sweeper               func(context.Context, ops.SweepOptions, io.Writer) error // nil: ops.SweepWorktrees
	NoRedCheck            []string                                                 // branches exempt from the red check (--no-red-check)
	AllowRevert           bool                                                     // SHIP_ALLOW_REVERT: a revert is reported, not refused
	GateTokenFile         string                                                   // exported as FOREMAN_GATE_TOKEN_FILE for the dev push
	DryRun, NoDeploy      bool
	Check                 bool // pre-flight (D-519): a dry-run that runs every gate and reports PASS or FAIL for each
	OnlyDeploy            bool
	LockPath, RecordDir   string
	Session               string        // who the lock names as its holder
	LockPoll              time.Duration // how often a waiter retries the lock; 0: 5s
}

// Ship is one configured run.
type Ship struct {
	Config
	Git    Git
	Clock  clock.Clock
	CI     CI
	Gates  Gates
	Spec   SpecTools
	Deploy Deployer
	// Privacy is foreman's own privacy gate over base..head of the repository
	// at dir (D-715); nil publishes nothing.
	Privacy   func(ctx context.Context, dir, base, head string) error
	Out       io.Writer
	ProcGuard func() error  // nil: no process-group check
	Pressure  func() string // why the machine is too busy for the gates ("" if quiet); nil: no machine check (D-587)
	redDone   bool          // the red check already ran (a batch retried one by one)
	failed    bool          // Check: a gate has failed and the run goes on to the next
}

func skippable() []string { return []string{"size", "deadcode", "advisor"} }

func (s *Ship) say(format string, a ...any) { fmt.Fprintf(s.Out, "[ship] "+format+"\n", a...) }

// Run executes the whole ship and returns its exit code.
func (s *Ship) Run(ctx context.Context) int {
	if s.Check {
		s.DryRun, s.NoDeploy = true, true
	}
	if code := s.validate(); code != ExitOK {
		return code
	}
	rc := NewRecorder(s.RecordDir, s.Clock)
	if !s.DryRun { // a dry-run writes nothing shared, so it neither waits nor recovers
		session := s.Session
		if session == "" {
			session = "unnamed"
		}
		poll := s.LockPoll
		if poll <= 0 {
			poll = 5 * time.Second
		}
		unlock, err := AcquireLock(ctx, s.LockPath, Holder{Session: session, PID: os.Getpid(), Started: s.Clock.Now()}, s.Clock, poll, s.say)
		if err != nil {
			s.say("cannot take the ship lock: %v", err)
			if c, ok := interrupted(ctx, false); ok {
				return c
			}
			return ExitPrecondition
		}
		defer unlock()
		s.recoverCrashed(ctx, rc)
	}
	rec := &Record{ID: fmt.Sprintf("%s-%d", s.Clock.Now().UTC().Format("20060102-150405"), os.Getpid()), PID: os.Getpid(), Started: s.Clock.Now(), Branches: s.Branches, Phase: "preflight"}
	_ = rc.Save(*rec)
	code := s.run(ctx, rec)
	s.checkEnd(code)
	rec.Exit, rec.Ended = code, s.Clock.Now()
	if err := rc.Save(*rec); err != nil {
		s.say("cannot write run record: %v", err)
	}
	_ = Prune(s.RecordDir, s.Clock.Now(), 7*24*time.Hour)
	return code
}

func (s *Ship) validate() int {
	if s.Check && s.OnlyDeploy {
		s.say("--check and --only-deploy cannot be combined")
		return ExitPrecondition
	}
	if len(s.Branches) == 0 && !s.OnlyDeploy {
		s.say("usage: foreman ship [--dry-run] [--check] [--no-deploy] [--only-deploy] [--skip <gate>] [--no-red-check <branch>] [--no-deadcode <branch>] [--no-advisor <branch>] <branch>...")
		return ExitPrecondition
	}
	for _, b := range s.Branches {
		if b == "main" || b == "design/v1-spec" || b == s.Dev {
			s.say("refuse branch %s", b)
			return ExitPrecondition
		}
	}
	for flag, names := range map[string][]string{"--no-red-check": s.NoRedCheck, "--no-deadcode": s.NoDeadcode, "--no-advisor": s.NoAdvisor} {
		for _, b := range names {
			if !slices.Contains(s.Branches, b) {
				s.say("%s %q is not one of the branches being shipped", flag, b)
				return ExitPrecondition
			}
		}
	}
	for _, g := range s.Skip {
		if !slices.Contains(skippable(), g) {
			s.say("--skip %q is not allowed (only %s)", g, strings.Join(skippable(), ", "))
			return ExitPrecondition
		}
	}
	return ExitOK
}

// recoverCrashed closes records an earlier ship left unfinished (a live
// dry-run's record is not one) and removes the private worktrees it left. No
// shared ref was written by it, so there is nothing to restore (D-344).
func (s *Ship) recoverCrashed(ctx context.Context, rc *Recorder) {
	s.dropStaleWorktrees(ctx)
	entries, _ := os.ReadDir(s.RecordDir)
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		old, err := readRecord(filepath.Join(s.RecordDir, e.Name()))
		if err != nil || !old.Ended.IsZero() || pidAlive(old.PID) {
			continue
		}
		old.Message = "recovered: run ended without a record"
		s.say("%s (run %s)", old.Message, old.ID)
		old.Ended = s.Clock.Now()
		old.Exit = ExitInterrupted
		_ = rc.Save(old)
	}
}

func (s *Ship) save(rec *Record, phase string) {
	rec.Phase = phase
	_ = NewRecorder(s.RecordDir, s.Clock).Save(*rec)
}

// interrupted maps a cancelled context to its exit code.
func interrupted(ctx context.Context, pushed bool) (int, bool) {
	if ctx.Err() == nil {
		return 0, false
	}
	if pushed {
		return ExitAfterPush, true
	}
	return ExitInterrupted, true
}

// awaitVerdicts waits for CI while the slow gate runs beside it. A bad CI
// verdict does not cancel the slow gate: both verdicts are collected (D-330),
// each reason printed once, as soon as it is known. CI failure outranks a gate
// failure.
func (s *Ship) awaitVerdicts(ctx context.Context, rec *Record, in GateInput, tested string, pushedAt time.Time) int {
	var wg sync.WaitGroup
	var mu sync.Mutex // orders the two reports
	var ciErr, slowErr error
	slowDone := false
	wg.Add(2)
	go func() {
		defer wg.Done()
		err := s.waitCI(ctx, tested, pushedAt, rec)
		mu.Lock()
		defer mu.Unlock()
		ciErr = err
		if err == nil || ctx.Err() != nil {
			return
		}
		wait := ""
		if !slowDone {
			wait = "; waiting for the slow gate to finish"
		}
		s.say("CI failed: %v%s", err, wait)
	}()
	go func() {
		defer wg.Done()
		err := s.Gates.Slow(ctx, in)
		mu.Lock()
		defer mu.Unlock()
		slowErr, slowDone = err, true
		if err != nil && ctx.Err() == nil {
			s.say("slow gate failed: %v", err)
		}
	}()
	wg.Wait()
	if c, ok := interrupted(ctx, false); ok {
		return c
	}
	if ciErr != nil {
		return ExitCI
	}
	if slowErr != nil {
		return ExitGate
	}
	return ExitOK
}

func (s *Ship) run(ctx context.Context, rec *Record) int {
	if s.ProcGuard != nil {
		if err := s.ProcGuard(); err != nil {
			s.say("%v", err)
			return ExitPrecondition
		}
	}
	if s.OnlyDeploy {
		return s.onlyDeploy(ctx, rec, s.Remote+"/"+s.Dev)
	}
	if !s.awaitQuiet(ctx) {
		if c, ok := interrupted(ctx, false); ok {
			return c
		}
		return ExitPrecondition
	}
	out := s.attempt(ctx, rec)
	if out.ciRejected && len(out.kept) > 1 && !s.DryRun {
		return s.oneByOne(ctx, rec, out.kept)
	}
	if out.pushed == "" {
		return out.code
	}
	if out.kept != nil {
		s.Branches = out.kept // a branch the red check dropped is not cleaned up
	}
	return s.landed(ctx, rec, out.pushed)
}

// onlyDeploy deploys and verifies the remote dev branch; a dry-run only says
// which commit it would deploy.
func (s *Ship) onlyDeploy(ctx context.Context, rec *Record, remoteDev string) int {
	if _, err := s.Git.Run(ctx, "fetch", "-q", s.Remote, s.Dev); err != nil {
		s.say("fetch failed: %v", err)
		return ExitPrecondition
	}
	sha, err := s.Git.Run(ctx, "rev-parse", remoteDev)
	if err != nil {
		return ExitPrecondition
	}
	sha = strings.TrimSpace(sha)
	if s.DryRun {
		s.say("would deploy %.7s", sha)
		return ExitOK
	}
	return s.deploy(ctx, rec, sha)
}

// CheckProcessGroup refuses to run inside the live service's process group:
// the deploy restarts the service and would signal this process too.
func CheckProcessGroup(own, service int) error {
	if service > 0 && own == service {
		return errors.New("ship runs in the foreman service's process group; start it from a separate terminal or session")
	}
	return nil
}
