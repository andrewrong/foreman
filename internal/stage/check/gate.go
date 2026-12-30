package check

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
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
	// Rules is what was loaded: word-lists, builtin-only, or not-run when
	// the gate refused before loading anything.
	Rules    string
	Duration time.Duration
	At       time.Time
}

// GateProof is what makes a gate run provable.
type GateProof struct {
	Project string
	// RequireTerms: the project declares a word list of its own, which must
	// hold at least one word.
	RequireTerms bool
	Clock        clock.Clock
	// Pre refuses before the library is called.
	Pre    func() error
	Record func(context.Context, GateRun)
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
	}
	err := p.allowed(gate)
	if err == nil {
		err = bounded(ctx, clk, func(ctx context.Context) error { return gate.Check(ctx, dir, base, head) })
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

func (p GateProof) allowed(gate privguard.PushGate) error {
	if p.Pre != nil {
		if err := p.Pre(); err != nil {
			return err
		}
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
