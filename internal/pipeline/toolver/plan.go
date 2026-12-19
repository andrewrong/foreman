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
	// MaxOpen is the unfinished tool-version requirements at once across all
	// projects (D-540); the others are filed on later ticks as these end.
	MaxOpen = 2
	// rejectedPrefix marks a tool_requests row for a draft the inbox rejected;
	// the rest of req_id is the reason.
	rejectedPrefix = "rejected: "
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
	// Open reports whether the project has an unfinished tool-version requirement
	// (not merged or dropped), judged from the stored requirements (OpenIn).
	Open func(ctx context.Context, project string) (bool, error)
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
	projects := p.d.Projects()
	open := 0 // unfinished tool-version requirements, an open one keeps counting
	for _, project := range projects {
		if follow, decided, err := p.d.Store.Following(project); err != nil || !decided || !follow {
			continue
		}
		if o, err := p.d.Open(ctx, project); err == nil && o {
			open++
		}
	}
	for _, project := range projects {
		if err := p.project(ctx, project, table, &open); err != nil {
			errs = append(errs, fmt.Errorf("toolver: %s: %w", project, err))
		}
	}
	return errors.Join(errs...)
}

func goNode(diffs []Diff) bool {
	return slices.ContainsFunc(diffs, func(d Diff) bool { return d.Tool == "go" || d.Tool == "node" })
}

func (p *Planner) project(ctx context.Context, project string, table map[string]string, open *int) error {
	follow, decided, err := p.d.Store.Following(project)
	if err != nil || !decided || !follow {
		return err
	}
	fs, err := p.d.Store.filings(ctx, project)
	if err != nil {
		return err
	}
	isOpen, err := p.d.Open(ctx, project)
	if err != nil || isOpen {
		return err // never two open tool requirements; compare again once it ends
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
	if len(fs) > 0 {
		if wait, err := p.mustWait(ctx, project, fs, target, goNode(diffs)); err != nil || wait {
			return err
		}
	}
	if *open >= MaxOpen {
		return nil
	}
	id, problems, err := p.d.Submit(ctx, project, NewDraft(diffs))
	if err == nil && len(problems) > 0 {
		reason := strings.Join(problems, "; ")
		if rerr := p.d.Store.record(ctx, project, rejectedPrefix+reason, target); rerr != nil {
			return rerr
		}
		return fmt.Errorf("draft rejected: %s", reason)
	}
	if err != nil {
		return err
	}
	*open++
	return p.d.Store.record(ctx, project, id, target)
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
			if reason, ok := strings.CutPrefix(last.reqID, rejectedPrefix); ok {
				text = fmt.Sprintf("tool versions: %s: the inbox rejected the requirement for %s %d times (%s); no more are filed until the target changes", project, target, n, reason)
			}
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
