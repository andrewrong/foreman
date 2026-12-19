package toolver

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/spec/model"
)

const (
	// BatchEvery is how often a requirement may be filed for differences only in
	// tools other than go and node.
	BatchEvery = 7 * 24 * time.Hour
	// RefileAfter is the least time between two filings for the same target set.
	RefileAfter = 24 * time.Hour
	// MaxFilings is the filings for one target set: the first and two refiles.
	MaxFilings = 3
)

// Deps are what the Planner is given; the daemon wires them (D-537).
type Deps struct {
	Clock    clock.Clock
	Store    *Store
	Projects func() []string // the served projects
	// ReadMise is mise.toml at the default branch head; ok is false when the
	// project has none.
	ReadMise func(ctx context.Context, project string) (content []byte, ok bool, err error)
	// Submit files a program-submitted requirement (lifecycle.Drafts.SubmitProgram).
	Submit func(ctx context.Context, project string, d model.Draft) (id string, problems []string, err error)
	// Open reports whether a requirement is still running (not merged, failed or dropped).
	Open func(ctx context.Context, reqID string) (bool, error)
	// Note leaves a note for the main window (not a message to the owner).
	Note func(ctx context.Context, text string) error
}

// Planner files the requirements that make following projects' mise.toml follow
// the table.
type Planner struct{ d Deps }

// New returns a Planner.
func New(d Deps) *Planner { return &Planner{d: d} }

// Run compares every following, served project with the table and files what is
// due. One project's failure does not hold up the others; the returned error
// names every project that failed.
func (p *Planner) Run(ctx context.Context) error {
	rows, err := p.d.Store.List()
	if err != nil {
		return err
	}
	table := map[string]string{}
	for _, r := range rows {
		table[r.Tool] = r.Version
	}
	var errs []error
	for _, project := range p.d.Projects() {
		if err := p.project(ctx, project, table); err != nil {
			errs = append(errs, fmt.Errorf("toolver: %s: %w", project, err))
		}
	}
	return errors.Join(errs...)
}

func goNode(diffs []Diff) bool {
	return slices.ContainsFunc(diffs, func(d Diff) bool { return d.Tool == "go" || d.Tool == "node" })
}

func (p *Planner) project(ctx context.Context, project string, table map[string]string) error {
	follow, decided, err := p.d.Store.Following(project)
	if err != nil || !decided || !follow {
		return err
	}
	fs, err := p.d.Store.filings(ctx, project)
	if err != nil {
		return err
	}
	var last *filing
	if len(fs) > 0 {
		last = &fs[0]
		if open, err := p.settle(ctx, last); err != nil || open {
			return err // never two open tool requirements; compare again once it ends
		}
	}
	mise, ok, err := p.d.ReadMise(ctx, project)
	if err != nil || !ok {
		return err
	}
	diffs, err := Compare(mise, table)
	if err != nil || len(diffs) == 0 {
		return err
	}
	target := Target(diffs)
	if last != nil {
		if wait, err := p.mustWait(ctx, project, fs, target, goNode(diffs)); err != nil || wait {
			return err
		}
	}
	id, problems, err := p.d.Submit(ctx, project, NewDraft(diffs))
	if err == nil && len(problems) > 0 {
		err = fmt.Errorf("draft rejected: %s", strings.Join(problems, "; "))
	}
	if err != nil {
		return err
	}
	return p.d.Store.record(ctx, project, id, target)
}

// settle reports whether the newest filing is still open; one that ended is
// stamped so Open is asked no more.
func (p *Planner) settle(ctx context.Context, last *filing) (open bool, err error) {
	if !last.ended.IsZero() {
		return false, nil
	}
	if open, err = p.d.Open(ctx, last.reqID); err != nil || open {
		return open, err
	}
	return false, p.d.Store.markEnded(ctx, last.id)
}

// mustWait applies the cadence and the refile limit to a new filing for target
// after the project's earlier filings fs (newest first, not empty): a go or node
// difference is never held back unless it is a refile; the others wait for the
// weekly batch. At the refile limit it leaves one note and stops.
func (p *Planner) mustWait(ctx context.Context, project string, fs []filing, target string, urgent bool) (bool, error) {
	last, now := fs[0], p.d.Clock.Now()
	if last.target == target {
		n := 0
		for _, f := range fs {
			if f.target != target {
				break
			}
			n++
		}
		if n >= MaxFilings {
			if last.noted {
				return true, nil
			}
			text := fmt.Sprintf("tool versions: %s: the requirement for %s failed %d times; no more are filed until the target changes", project, target, n)
			if err := p.d.Note(ctx, text); err != nil {
				return true, err
			}
			return true, p.d.Store.markNoted(ctx, last.id)
		}
		if now.Before(last.filed.Add(RefileAfter)) {
			return true, nil
		}
	}
	return !urgent && now.Before(last.filed.Add(BatchEvery)), nil
}
