package check

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/privguard"
)

// GateTimeLimit bounds one privacy gate scan; over it the gate fails closed.
const GateTimeLimit = 5 * time.Minute

// GateRun is the record of one privacy gate run (D-692): counts only, never
// words or matched values.
type GateRun struct {
	Project, Requirement, Step string
	Commit                     string
	Result                     string // clean, refused or error
	Version                    string // of privguard
	GlobalWords, ProjectWords  int
	SuspiciousLines            int `json:",omitempty"` // of the lists: may match nothing (D-718)
	// Rules is what was loaded: word-lists, builtin-only, or not-run when
	// the gate refused before loading anything.
	Rules    string
	Duration time.Duration
	At       time.Time
}

// LeakScanner is the secret scanner of the projects' CI (leaks.Scanner).
type LeakScanner interface {
	Scan(ctx context.Context, dir, base, head, trusted string) ([]privguard.Finding, error)
}

// GateProof is what makes a gate run provable.
type GateProof struct {
	Project string
	// RequireTerms: the project declares a word list of its own, which must
	// hold at least one word.
	RequireTerms bool
	Clock        clock.Clock
	Record       func(context.Context, GateRun)
	// Identities are the configured "name <email>" of foreman and its sessions;
	// a commit GitHub does not have yet must carry one (D-708).
	Identities []string
	// Leaks is the second scanner, run unless LeaksWaived gives a reason;
	// without either, nothing passes.
	Leaks       LeakScanner
	LeaksWaived string
	// Whole: the stops look at commits GitHub already has too (before a merge,
	// D-740).
	Whole bool
	// Marks holds what the owner let through; nil: nothing, and no question.
	Marks *integrate.MarkStore
	// DefaultRef is the default branch in the scanned repository, if known.
	DefaultRef string
}

// Scan runs gate over base..head, turning a panic of the library or a scan
// over GateTimeLimit into an error, and records the run.
func (p GateProof) Scan(ctx context.Context, gate privguard.PushGate, requirement, step, dir, base, head string) error {
	clk := p.Clock
	if clk == nil {
		clk = clock.Real()
	}
	start := clk.Now()
	run := GateRun{Project: p.Project, Requirement: requirement, Step: step, Commit: head, Result: "clean",
		Version: privguardVersion(), Rules: "word-lists", At: start}
	if gate.BuiltinOnly {
		run.Rules = "builtin-only"
	} else {
		run.GlobalWords, run.ProjectWords = wordCount(gate.TermsPath), wordCount(gate.ProjectTermsPath)
		run.SuspiciousLines = integrate.GateListWarnings(gate)
	}
	err := p.ListsReady(gate)
	if err == nil {
		err = bounded(ctx, clk, func(ctx context.Context) error { return p.both(ctx, gate, dir, base, head) })
	} else {
		run.Rules = "not-run"
	}
	var refused *privguard.Refusal
	switch {
	case errors.As(err, &refused):
		run.Result = "refused"
	case err != nil:
		run.Result = "error"
	}
	run.Duration = clk.Now().Sub(start)
	if p.Record != nil {
		p.Record(context.WithoutCancel(ctx), run)
	}
	return err
}

// both runs the stops no setting turns off (D-708), privguard and, unless
// waived, gitleaks; one refusal holds them all.
func (p GateProof) both(ctx context.Context, gate privguard.PushGate, dir, base, head string) error {
	stopped, err := integrate.GateStops(ctx, gate, p.Identities, dir, base, head, p.DefaultRef)
	if p.Whole && err == nil {
		stopped, err = integrate.GateWhole(ctx, gate, dir, base, head)
	}
	if err != nil {
		return err
	}
	// What hides text from a scanner is refused before privguard, which may
	// fail on it and pass it for the environment's fault.
	if slices.ContainsFunc(stopped, func(f privguard.Finding) bool { return f.Kind == "control-character" }) {
		return &privguard.Refusal{Findings: stopped}
	}
	err = gate.Check(ctx, dir, base, head)
	refused := &privguard.Refusal{}
	if err != nil && !errors.As(err, &refused) {
		return err
	}
	found, strict, mask, err := integrate.GateMarked(ctx, gate, dir, base, head, p.DefaultRef, refused.Findings)
	if err != nil {
		return err
	}
	found = append(found, stopped...)
	if strings.TrimSpace(p.LeaksWaived) == "" {
		if p.Leaks == nil {
			return errors.New("privacy gate: no gitleaks scanner set; nothing passed")
		}
		leaked, err := p.Leaks.Scan(ctx, dir, base, head, p.DefaultRef)
		if err != nil {
			return err
		}
		found = append(found, leaked...)
	}
	return p.Marks.Sort(ctx, p.Project, dir, found, strict, mask)
}

// ListsReady refuses before anything is scanned or sent: a word list the
// project needs is missing, empty or unusable.
func (p GateProof) ListsReady(gate privguard.PushGate) error {
	if err := integrate.GateLists(gate, p.Project); err != nil {
		return err
	}
	if p.RequireTerms && privguard.StateOfTerms(gate.ProjectTermsPath) != privguard.TermsFilled {
		return fmt.Errorf("privacy gate: project %s sets require_terms, but config/projects/%s.terms.txt is missing, unreadable or has no word", p.Project, p.Project)
	}
	return nil
}

// bounded runs scan in its own goroutine. The library does not watch ctx while
// matching, so a scan over the limit is left behind rather than waited for.
// The panic value is dropped: it may quote what was being scanned.
func bounded(ctx context.Context, clk clock.Clock, scan func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	limit := clk.NewTimer(GateTimeLimit)
	defer limit.Stop()
	done := make(chan error, 1)
	go func() {
		defer func() {
			if recover() != nil {
				done <- errors.New("privacy gate: panic in the privguard library; nothing passed")
			}
		}()
		done <- scan(ctx)
	}()
	select {
	case err := <-done:
		return err
	case <-limit.C():
		return fmt.Errorf("privacy gate: scan over its time limit of %s; nothing passed", GateTimeLimit)
	case <-ctx.Done():
		return fmt.Errorf("privacy gate: scan stopped, nothing passed: %w", ctx.Err())
	}
}

// wordCount is the number of words in the list at path; 0 when there is none
// or it cannot be read (the scan itself then fails).
func wordCount(path string) int {
	words, err := privguard.LoadTermsAll(path)
	if err != nil {
		return 0
	}
	return len(words)
}

func privguardVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, d := range info.Deps {
			if d.Path == "github.com/andrewrong/privguard" {
				return d.Version
			}
		}
	}
	return "unknown"
}
