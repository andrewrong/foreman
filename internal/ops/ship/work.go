package ship

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Private worktrees are named by what they are for, so the lock holder may sweep
// the leftovers of a crashed ship without touching a live dry-run.
const (
	shipTreePrefix = "ship-wt-"
	dryTreePrefix  = "ship-dry-"
)

// outcome is what one attempt at shipping a set of branches came to.
type outcome struct {
	code       int
	pushed     string   // the commit dev was fast-forwarded to; empty when none
	ciRejected bool     // CI judged the merged tree red (a batch may then be retried singly)
	kept       []string // the branches that survived the red check
}

// begin fetches origin dev and checks it out, detached, in a private temporary
// worktree. Everything a ship does to the tree happens there, so no ref or
// working tree shared with other sessions is written (D-344). The returned
// copy of s works in that tree.
func (s *Ship) begin(ctx context.Context, rec *Record) (*Ship, func(), int) {
	remoteDev := s.Remote + "/" + s.Dev
	if _, err := s.Git.Run(ctx, "fetch", "-q", s.Remote, s.Dev); err != nil {
		s.say("fetch failed: %v", err)
		return nil, nil, ExitPrecondition
	}
	base, err := s.Git.Run(ctx, "rev-parse", remoteDev)
	if err != nil {
		s.say("cannot resolve %s: %v", remoteDev, err)
		return nil, nil, ExitPrecondition
	}
	prefix := shipTreePrefix
	if s.DryRun {
		prefix = dryTreePrefix
	}
	dir, err := os.MkdirTemp("", prefix)
	if err != nil {
		s.say("cannot create a private worktree: %v", err)
		return nil, nil, ExitPrecondition
	}
	if _, err := s.Git.Run(ctx, "worktree", "add", "-q", "--detach", dir, strings.TrimSpace(base)); err != nil {
		_ = os.RemoveAll(dir)
		s.say("cannot create a private worktree: %v", err)
		return nil, nil, ExitPrecondition
	}
	cleanup := func() {
		bg := context.Background()
		_, _ = s.Git.Run(bg, "worktree", "remove", "--force", dir)
		_ = os.RemoveAll(dir)
		_, _ = s.Git.Run(bg, "worktree", "prune")
	}
	p := *s
	p.Git = Git{Dir: dir, Env: s.Git.Env}
	p.Gates.SetDir(dir)
	p.Spec.SetDir(dir)
	rec.Base = strings.TrimSpace(base)
	return &p, cleanup, ExitOK
}

// dropStaleWorktrees removes private worktrees a crashed ship left behind. Only
// the holder of the lock calls it, and live dry-runs use another prefix.
func (s *Ship) dropStaleWorktrees(ctx context.Context) {
	for _, p := range s.otherWorktrees(ctx) {
		if strings.HasPrefix(filepath.Base(p), shipTreePrefix) {
			_, _ = s.Git.Run(ctx, "worktree", "remove", "--force", p)
			_ = os.RemoveAll(p)
		}
	}
	_, _ = s.Git.Run(ctx, "worktree", "prune")
}

// attempt ships s.Branches once in a private worktree of its own.
func (s *Ship) attempt(ctx context.Context, rec *Record) outcome {
	p, cleanup, code := s.begin(ctx, rec)
	if code != ExitOK {
		return outcome{code: code}
	}
	defer cleanup()
	return p.work(ctx, rec)
}

// resolve fills the gate input: BASE and the merge base of every branch.
func (s *Ship) resolve(ctx context.Context, base string) (GateInput, int) {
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

// work runs the pipeline up to and including the dev push in the private
// worktree s.Git points at; the tree is thrown away afterwards, so a failure
// needs no restore.
func (s *Ship) work(ctx context.Context, rec *Record) outcome {
	in, code := s.resolve(ctx, rec.Base)
	if code != ExitOK {
		return outcome{code: code}
	}
	if !s.redDone {
		if code := s.redPhase(ctx, rec, &in); code != ExitOK {
			return outcome{code: code}
		}
	}
	kept := slices.Clone(s.Branches)
	if code := s.revertPhase(ctx, in); code != ExitOK {
		s.verdict("revert", false)
		return outcome{code: code, kept: kept}
	}
	fail := func(code int) outcome { return outcome{code: code, kept: kept} }
	s.save(rec, "merge")
	if code := s.mergeAll(ctx, rec); code != ExitOK {
		s.verdict("merge", false)
		return fail(code)
	}
	s.verdict("merge", true)
	if c, ok := interrupted(ctx, false); ok {
		return fail(c)
	}
	// Before the slow gates, so that a finding costs little (D-715).
	merged, err := s.head(ctx)
	if err != nil {
		return fail(ExitGate)
	}
	s.save(rec, "privacy")
	passed := s.cleared(ctx, rec.Base, merged)
	if !passed && !s.Check {
		return fail(ExitGate)
	}
	s.save(rec, "gate")
	if err := s.Gates.Fast(ctx, in); err != nil {
		s.say("fast gate failed: %v", err)
		s.verdict("fast", false)
		if !s.Check { // a check reports the slow gate too: one run shows every failure
			return fail(ExitGate)
		}
	} else {
		s.verdict("fast", true)
	}
	tested, err := s.head(ctx)
	if err != nil {
		return fail(ExitGate)
	}
	if s.Check {
		return outcome{code: s.checkSlow(ctx, in), kept: kept}
	}
	if s.DryRun {
		return outcome{code: s.dryRunTail(ctx, in, tested), kept: kept}
	}
	// Both pushes below send tested: a commit added since the gate is scanned too.
	if tested != merged && !s.cleared(ctx, rec.Base, tested) {
		return fail(ExitGate)
	}
	ciGit := s.Git
	ciGit.Operator = true
	if err := ciGit.pushRef(ctx, s.Remote, tested, s.CIBranch, "-q", "--force"); err != nil {
		s.say("push %s failed: %v", s.CIBranch, err)
		return fail(ExitCI)
	}
	pushedAt := s.Clock.Now()
	s.save(rec, "ci")
	s.say("pushed %s %.7s; waiting for CI, slow gate running alongside", s.CIBranch, tested)

	if code := s.awaitVerdicts(ctx, rec, in, tested, pushedAt); code != ExitOK {
		return outcome{code: code, kept: kept, ciRejected: code == ExitCI}
	}
	s.say("CI=green")
	devGit := s.Git
	devGit.Operator, devGit.Env = true, slices.Clone(s.Git.Env)
	if s.GateTokenFile != "" {
		devGit.Env = append(devGit.Env, "FOREMAN_GATE_TOKEN_FILE="+s.GateTokenFile)
	}
	if err := devGit.Push(ctx, s.Remote, s.Dev, tested); err != nil {
		s.say("push %s refused: %v; nothing on %s was overwritten, ship again", s.Dev, err, s.Remote)
		return fail(ExitCI)
	}
	rec.Pushed = tested
	s.save(rec, "pushed")
	s.say("%s=pushed %.7s", s.Dev, tested)
	return outcome{pushed: tested, kept: kept}
}

// oneByOne retries the branches of a batch CI rejected, one per attempt, each on
// top of what the earlier ones pushed: a good branch still ships and the bad one
// is named. The result is the first failure's code, or the deploy's.
func (s *Ship) oneByOne(ctx context.Context, rec *Record, branches []string) int {
	s.say("batch failed, retrying one by one: %s", strings.Join(branches, ", "))
	code, last := ExitOK, ""
	var shipped []string
	for _, b := range branches {
		sub := *s
		sub.Branches, sub.redDone = []string{b}, true
		out := sub.attempt(ctx, rec)
		if out.pushed != "" {
			s.say("%s: shipped (%.7s)", b, out.pushed)
			last = out.pushed
			shipped = append(shipped, b)
			continue
		}
		s.say("%s: failed (exit %d)", b, out.code)
		if code == ExitOK {
			code = out.code
		}
		if ctx.Err() != nil {
			break
		}
	}
	if last == "" {
		return code
	}
	s.Branches = shipped // only what went out is cleaned up
	if c := s.landed(ctx, rec, last); c != ExitOK {
		return c
	}
	return code
}

// landed follows a successful dev push: the main worktree catches up, then the
// run deploys or, with --no-deploy, tidies the shipped worktrees.
func (s *Ship) landed(ctx context.Context, rec *Record, pushed string) int {
	bg := context.Background()
	s.fastForwardLocal(bg)
	if s.NoDeploy {
		s.dropWorktrees(bg)
		return ExitOK
	}
	return s.deploy(ctx, rec, pushed)
}

// fastForwardLocal moves the main worktree's dev to origin dev, but only when
// that is a plain fast-forward of a clean checkout of dev; anything else is left
// as it is (D-344).
func (s *Ship) fastForwardLocal(ctx context.Context) {
	remoteDev := s.Remote + "/" + s.Dev
	skip := func(format string, a ...any) { s.say("main worktree left as it is: "+format, a...) }
	cur, _ := s.Git.Run(ctx, "branch", "--show-current")
	if cur = strings.TrimSpace(cur); cur != s.Dev {
		skip("on %q, not %s", cur, s.Dev)
		return
	}
	if st, err := s.Git.Run(ctx, "status", "--porcelain", "--untracked-files=no"); err != nil || strings.TrimSpace(st) != "" {
		skip("%s has uncommitted changes", s.Dev)
		return
	}
	if _, err := s.Git.Run(ctx, "merge-base", "--is-ancestor", remoteDev, "HEAD"); err == nil {
		return // already there or ahead
	}
	if _, err := s.Git.Run(ctx, "merge", "-q", "--ff-only", remoteDev); err != nil {
		skip("%s has diverged from %s", s.Dev, remoteDev)
		return
	}
	s.say("%s fast-forwarded to %s", s.Dev, remoteDev)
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
			if len(files) > 0 {
				var resolved bool
				resolved, err = s.automerge(ctx, files)
				if resolved {
					s.say("merged %s (spec conflict auto-resolved)", b)
					continue
				}
			}
			if errors.Is(err, errHookRefused) {
				s.say("a commit hook refused the merge of %s; fix what it reports and ship again:\n%v", b, err)
				return ExitGate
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
		if _, err := s.Git.asOperator().Run(ctx, "commit", "-q", "-m", "spec: regenerate tests.yaml after merge", "--", specTests); err != nil {
			s.say("cannot commit tests.yaml: %v", err)
			return ExitGate
		}
		s.say("regenerated tests.yaml after merge")
	}
	return ExitOK
}

// automerge resolves a conflict confined to the two generated or append-only
// spec files: decisions.yaml by union, tests.yaml by regeneration; the result
// must pass the spec lint, otherwise it stays a real conflict. The error is
// errHookRefused when the resolved merge cannot be committed (D-725), and
// otherwise nil: it is a conflict.
func (s *Ship) automerge(ctx context.Context, files []string) (bool, error) {
	for _, f := range files {
		if f != specDecisions && f != specTests {
			return false, nil
		}
	}
	dir, err := os.MkdirTemp("", "ship-merge-")
	if err != nil {
		return false, nil
	}
	defer os.RemoveAll(dir)
	if slices.Contains(files, specDecisions) {
		var p [3]string
		for i, stage := range []string{":1:", ":2:", ":3:"} {
			body, err := s.Git.Run(ctx, "show", stage+specDecisions)
			if err != nil {
				return false, nil
			}
			p[i] = filepath.Join(dir, fmt.Sprint(i))
			if os.WriteFile(p[i], []byte(body), 0o644) != nil {
				return false, nil
			}
		}
		if _, err := s.Git.Run(ctx, "merge-file", "-q", "--union", p[1], p[0], p[2]); err != nil {
			return false, nil
		}
		merged, err := os.ReadFile(p[1])
		if err != nil || os.WriteFile(filepath.Join(s.Git.Dir, specDecisions), merged, 0o644) != nil {
			return false, nil
		}
	}
	if slices.Contains(files, specTests) {
		ours, err := s.Git.Run(ctx, "show", ":2:"+specTests)
		if err != nil || os.WriteFile(filepath.Join(s.Git.Dir, specTests), []byte(ours), 0o644) != nil {
			return false, nil
		}
	}
	if s.Spec.Regenerate(ctx) != nil {
		return false, nil
	}
	if err := s.Spec.Lint(ctx); err != nil {
		s.say("spec auto-merge failed lint: %v", err)
		return false, nil
	}
	if _, err := s.Git.Run(ctx, "add", specDecisions, specTests); err != nil {
		return false, nil
	}
	if _, err = s.Git.asOperator().Run(ctx, "commit", "-q", "--no-edit"); err != nil {
		return false, fmt.Errorf("%w: %w", errHookRefused, err)
	}
	return true, nil
}
