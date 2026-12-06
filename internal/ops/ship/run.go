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
}

// SpecTools regenerate and lint the generated spec files.
type SpecTools interface {
	Regenerate(ctx context.Context) error
	Lint(ctx context.Context) error
}

// Current is the live deployment as the service reports it.
type Current struct {
	SHA     string
	Healthy bool
	Detail  string
}

// Deployer deploys the pushed dev branch and reports what is live. It is
// implemented by cmd/foreman (ops may not import the keeper).
type Deployer interface {
	Deploy(ctx context.Context) error
	Current(ctx context.Context) (Current, error)
}

// Config is the flag and [ship] configuration of one run.
type Config struct {
	Remote, Dev, CIBranch string
	CIPoll, CITimeout     time.Duration
	VerifyTimeout         time.Duration
	Branches, Skip        []string
	NoDeadcode, NoAdvisor []string // per-branch gate skips (--no-deadcode, --no-advisor)
	CleanupCmd            []string // worktree sweep run after a successful ship; empty: off
	NoRedCheck            []string // branches exempt from the red check (--no-red-check)
	AllowRevert           bool     // SHIP_ALLOW_REVERT: a revert is reported, not refused
	GateTokenFile         string   // exported as FOREMAN_GATE_TOKEN_FILE for the dev push
	DryRun, NoDeploy      bool
	OnlyDeploy            bool
	LockPath, RecordDir   string
}

// Ship is one configured run.
type Ship struct {
	Config
	Git       Git
	Clock     clock.Clock
	CI        CI
	Gates     Gates
	Spec      SpecTools
	Deploy    Deployer
	Out       io.Writer
	ProcGuard func() error // nil: no process-group check
}

func skippable() []string { return []string{"size", "deadcode", "advisor"} }

func (s *Ship) say(format string, a ...any) { fmt.Fprintf(s.Out, "[ship] "+format+"\n", a...) }

// Run executes the whole ship and returns its exit code.
func (s *Ship) Run(ctx context.Context) int {
	if code := s.validate(); code != ExitOK {
		return code
	}
	unlock, err := Lock(s.LockPath)
	if err != nil {
		s.say("%v", err)
		return ExitPrecondition
	}
	defer unlock()
	rc := NewRecorder(s.RecordDir, s.Clock)
	s.recoverCrashed(ctx, rc)
	rec := &Record{ID: s.Clock.Now().UTC().Format("20060102-150405"), Started: s.Clock.Now(), Branches: s.Branches, Phase: "preflight"}
	_ = rc.Save(*rec)
	code := s.run(ctx, rec)
	rec.Exit, rec.Ended = code, s.Clock.Now()
	if err := rc.Save(*rec); err != nil {
		s.say("cannot write run record: %v", err)
	}
	_ = Prune(s.RecordDir, s.Clock.Now(), 7*24*time.Hour)
	return code
}

func (s *Ship) validate() int {
	if len(s.Branches) == 0 && !s.OnlyDeploy {
		s.say("usage: foreman ship [--dry-run] [--no-deploy] [--only-deploy] [--skip <gate>] [--no-red-check <branch>] [--no-deadcode <branch>] [--no-advisor <branch>] <branch>...")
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

// recoverCrashed closes records an earlier ship left unfinished. One that never
// pushed dev gets dev restored to its BASE; one that pushed is only closed.
func (s *Ship) recoverCrashed(ctx context.Context, rc *Recorder) {
	entries, _ := os.ReadDir(s.RecordDir)
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		old, err := readRecord(filepath.Join(s.RecordDir, e.Name()))
		if err != nil || !old.Ended.IsZero() {
			continue
		}
		if old.Base != "" && old.Pushed == "" {
			if cur, _ := s.Git.Run(ctx, "branch", "--show-current"); strings.TrimSpace(cur) != s.Dev {
				_, _ = s.Git.Run(ctx, "checkout", "-f", s.Dev)
			}
			s.Git.Restore(ctx, old.Base)
			old.Message = "recovered: dev restored to " + old.Base
		} else {
			old.Message = "recovered: run ended without a record"
		}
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

// preflight checks the tree and the local dev branch and resolves BASE and the
// merge bases of the branches.
func (s *Ship) preflight(ctx context.Context, rec *Record) (GateInput, int) {
	remoteDev := s.Remote + "/" + s.Dev
	if out, err := s.Git.Run(ctx, "status", "--porcelain"); err != nil || strings.TrimSpace(out) != "" {
		s.say("working tree not clean")
		return GateInput{}, ExitPrecondition
	}
	if cur, _ := s.Git.Run(ctx, "branch", "--show-current"); strings.TrimSpace(cur) != s.Dev {
		s.say("on %s, switching to %s", strings.TrimSpace(cur), s.Dev)
		if _, err := s.Git.Run(ctx, "checkout", "-q", s.Dev); err != nil {
			s.say("cannot switch to %s", s.Dev)
			return GateInput{}, ExitPrecondition
		}
	}
	if _, err := s.Git.Run(ctx, "fetch", "-q", s.Remote, s.Dev); err != nil {
		s.say("fetch failed: %v", err)
		return GateInput{}, ExitPrecondition
	}
	if n, _ := s.Git.Run(ctx, "rev-list", "--count", "HEAD.."+remoteDev); strings.TrimSpace(n) != "0" {
		s.say("local %s behind %s", s.Dev, remoteDev)
		return GateInput{}, ExitPrecondition
	}
	base, err := s.Git.Run(ctx, "rev-parse", "HEAD")
	if err != nil {
		return GateInput{}, ExitPrecondition
	}
	base = strings.TrimSpace(base)
	rec.Base = base
	in := GateInput{Base: base, Skip: map[string]bool{}}
	for _, b := range s.Branches {
		mb, err := s.Git.Run(ctx, "merge-base", base, b)
		if err != nil {
			s.say("unknown branch %s", b)
			return GateInput{}, ExitPrecondition
		}
		in.Branches = append(in.Branches, Branch{
			Name: b, MergeBase: strings.TrimSpace(mb),
			NoDeadcode: slices.Contains(s.NoDeadcode, b), NoAdvisor: slices.Contains(s.NoAdvisor, b),
		})
	}
	for _, g := range s.Skip {
		in.Skip[g] = true
	}
	return in, ExitOK
}

// awaitVerdicts waits for CI while the slow gate runs beside it. A bad CI
// verdict does not cancel the slow gate: both verdicts are collected and every
// failure is reported at once (D-330). CI failure outranks a gate failure.
func (s *Ship) awaitVerdicts(ctx context.Context, rec *Record, in GateInput, tested string, pushedAt time.Time) int {
	var wg sync.WaitGroup
	var ciErr, slowErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		ciErr = s.waitCI(ctx, tested, pushedAt, rec)
		if ciErr != nil && ctx.Err() == nil {
			s.say("CI failed: %v; waiting for the slow gate to finish", ciErr)
		}
	}()
	go func() {
		defer wg.Done()
		slowErr = s.Gates.Slow(ctx, in)
	}()
	wg.Wait()
	if c, ok := interrupted(ctx, false); ok {
		return c
	}
	if ciErr != nil {
		if slowErr != nil {
			s.say("slow gate also failed: %v", slowErr)
		}
		return ExitCI
	}
	if slowErr != nil {
		s.say("slow gate failed: %v", slowErr)
		return ExitGate
	}
	return ExitOK
}

func (s *Ship) run(ctx context.Context, rec *Record) (code int) {
	bg := context.Background()
	if s.ProcGuard != nil {
		if err := s.ProcGuard(); err != nil {
			s.say("%v", err)
			return ExitPrecondition
		}
	}
	remoteDev := s.Remote + "/" + s.Dev
	if s.OnlyDeploy {
		return s.onlyDeploy(ctx, rec, remoteDev)
	}
	in, code := s.preflight(ctx, rec)
	if code != ExitOK {
		return code
	}
	base := in.Base
	if code := s.redPhase(ctx, rec, &in); code != ExitOK {
		return code
	}
	if code := s.revertPhase(ctx, in); code != ExitOK {
		return code
	}
	s.save(rec, "merge")

	pushed := false
	defer func() {
		if !pushed && (code != ExitOK || s.DryRun) {
			s.Git.Restore(bg, base)
			s.say("%s reset to %.7s (exit %d)", s.Dev, base, code)
		}
	}()
	if code := s.mergeAll(ctx, rec); code != ExitOK {
		return code
	}
	if c, ok := interrupted(ctx, false); ok {
		return c
	}
	s.save(rec, "gate")
	if err := s.Gates.Fast(ctx, in); err != nil {
		s.say("fast gate failed: %v", err)
		return ExitGate
	}
	tested, err := s.Git.Run(ctx, "rev-parse", "HEAD")
	if err != nil {
		return ExitGate
	}
	tested = strings.TrimSpace(tested)
	if s.DryRun {
		return s.dryRunTail(ctx, in, tested)
	}
	if _, err := s.Git.Run(ctx, "push", "-q", "--force-with-lease", s.Remote, "HEAD:refs/heads/"+s.CIBranch); err != nil {
		s.say("push %s failed: %v", s.CIBranch, err)
		return ExitCI
	}
	pushedAt := s.Clock.Now()
	s.save(rec, "ci")
	s.say("pushed %s %.7s; waiting for CI, slow gate running alongside", s.CIBranch, tested)

	if code := s.awaitVerdicts(ctx, rec, in, tested, pushedAt); code != ExitOK {
		return code
	}
	s.say("CI=green")
	devGit := s.Git
	if s.GateTokenFile != "" {
		devGit.Env = append(slices.Clone(s.Git.Env), "FOREMAN_GATE_TOKEN_FILE="+s.GateTokenFile)
	}
	if err := devGit.Push(ctx, s.Remote, s.Dev, base, tested); err != nil {
		s.say("push %s refused: %v", s.Dev, err)
		return ExitCI
	}
	pushed = true
	rec.Pushed = tested
	s.save(rec, "pushed")
	s.say("%s=pushed %.7s", s.Dev, tested)
	if s.NoDeploy {
		s.dropWorktrees(bg)
		return ExitOK
	}
	return s.deploy(ctx, rec, tested)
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

// dryRunTail runs the slow gate on the merged tree and prints what a real run
// would push and deploy; nothing leaves the machine.
func (s *Ship) dryRunTail(ctx context.Context, in GateInput, tested string) int {
	if err := s.Gates.Slow(ctx, in); err != nil {
		s.say("gate failed: %v", err)
		return ExitGate
	}
	s.say("would push %s %.7s", s.CIBranch, tested)
	s.say("would push %s %.7s once CI is green", s.Dev, tested)
	if !s.NoDeploy {
		s.say("would deploy %.7s", tested)
	}
	s.say("dry-run OK")
	return ExitOK
}

func (s *Ship) mergeAll(ctx context.Context, rec *Record) int {
	for _, b := range s.Branches {
		files, err := s.Git.TryMerge(ctx, b)
		if err != nil {
			if len(files) > 0 && s.automerge(ctx, files) {
				s.say("merged %s (spec conflict auto-resolved)", b)
				continue
			}
			rec.Conflicts = files
			if len(files) > 0 {
				s.say("conflict merging %s:\n  %s\nrebase %s onto %s/%s and ship again", b, strings.Join(files, "\n  "), b, s.Remote, s.Dev)
				return ExitConflict
			}
			s.say("merge of %s failed: %v", b, err)
			return ExitConflict
		}
		s.say("merged %s", b)
	}
	if err := s.Spec.Regenerate(ctx); err != nil {
		s.say("testtrace --write failed: %v", err)
		return ExitGate
	}
	if _, err := s.Git.Run(ctx, "diff", "--quiet", "--", specTests); err != nil {
		if _, err := s.Git.Run(ctx, "commit", "-q", "-m", "spec: regenerate tests.yaml after merge", "--", specTests); err != nil {
			s.say("cannot commit tests.yaml: %v", err)
			return ExitGate
		}
		s.say("regenerated tests.yaml after merge")
	}
	return ExitOK
}

// automerge resolves a conflict confined to the two generated or append-only
// spec files: decisions.yaml by union, tests.yaml by regeneration; the result
// must pass the spec lint, otherwise it stays a real conflict.
func (s *Ship) automerge(ctx context.Context, files []string) bool {
	for _, f := range files {
		if f != specDecisions && f != specTests {
			return false
		}
	}
	dir, err := os.MkdirTemp("", "ship-merge-")
	if err != nil {
		return false
	}
	defer os.RemoveAll(dir)
	if slices.Contains(files, specDecisions) {
		var p [3]string
		for i, stage := range []string{":1:", ":2:", ":3:"} {
			body, err := s.Git.Run(ctx, "show", stage+specDecisions)
			if err != nil {
				return false
			}
			p[i] = filepath.Join(dir, fmt.Sprint(i))
			if os.WriteFile(p[i], []byte(body), 0o644) != nil {
				return false
			}
		}
		if _, err := s.Git.Run(ctx, "merge-file", "-q", "--union", p[1], p[0], p[2]); err != nil {
			return false
		}
		merged, err := os.ReadFile(p[1])
		if err != nil || os.WriteFile(filepath.Join(s.Git.Dir, specDecisions), merged, 0o644) != nil {
			return false
		}
	}
	if slices.Contains(files, specTests) {
		ours, err := s.Git.Run(ctx, "show", ":2:"+specTests)
		if err != nil || os.WriteFile(filepath.Join(s.Git.Dir, specTests), []byte(ours), 0o644) != nil {
			return false
		}
	}
	if s.Spec.Regenerate(ctx) != nil {
		return false
	}
	if err := s.Spec.Lint(ctx); err != nil {
		s.say("spec auto-merge failed lint: %v", err)
		return false
	}
	if _, err := s.Git.Run(ctx, "add", specDecisions, specTests); err != nil {
		return false
	}
	_, err = s.Git.Run(ctx, "commit", "-q", "--no-edit")
	return err == nil
}

// CheckProcessGroup refuses to run inside the live service's process group:
// the deploy restarts the service and would signal this process too.
func CheckProcessGroup(own, service int) error {
	if service > 0 && own == service {
		return errors.New("ship runs in the foreman service's process group; start it from a separate terminal or session")
	}
	return nil
}
