// Package rows holds the plain row types the scheduler reads from work.db and
// the pure guard computations over them (deps, fix outcome, single_step). It
// never writes: only internal/pipeline/state does (C-01). It also holds the
// ports the scheduler asks of stages, the workspace and the forge (ports.go,
// project.go, runwatch.go) and the read queries (query.go).
package rows

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// TimeLayout is the fixed-width format internal/pipeline/state writes.
const TimeLayout = "2006-01-02T15:04:05.000000000Z07:00"

// Step is the part of a step the scheduler reads. It never writes the
// state columns; only state.Transition does (C-01).
type Step struct {
	ID, ReqID, Type, Goal string
	Seq                   int
	State, Stage, Reason  string
	Acceptance, DependsOn []string
	Deadline              time.Time // zero when none
	LastReviewed          string
	FixFor                string    // fix step: the integrate step it repairs
	TickErrors            int       // counters.tick_errors: handler errors in a row (D-151)
	QueuedAt              time.Time // when it began waiting for a slot; zero when not (D-187)
	Started               bool      // a Run of it has existed (an already-started code step ranks above a new one, D-189)
	RedGreen              bool      // blueprint pseudo step: the check walks the history for red-green and the PR body gets the coverage table (D-282)
}

// Req is the part of a requirement the scheduler reads.
type Req struct {
	ID, Priority, Branch, Hold string
	SessionRepo                string
	SessionRepoState           string // none|active|releasing|released
	BaseFixSHA                 string // the red base sha this requirement fixes (RES-BASE)
	Spec                       model.Spec
	BudgetTokens               int
	BudgetExtensions           int
}

// Run is an E-RUN row.
type Run struct {
	ID, Role, Status, Model string
	Effort                  string // the launch effort the run's tier asks for; empty: the configured one
}

const StepColumns = `id, req_id, seq, type, goal, state, stage, reason, acceptance, depends_on, deadline, last_reviewed_sha, fix_for, counters, queued_at, EXISTS (SELECT 1 FROM runs WHERE runs.step_id = steps.id)`

func ScanStep(sc interface{ Scan(...any) error }) (Step, error) {
	var s Step
	var reason, deadline, last, fixFor, queued sql.NullString
	var acc, deps, counters string
	if err := sc.Scan(&s.ID, &s.ReqID, &s.Seq, &s.Type, &s.Goal, &s.State, &s.Stage, &reason, &acc, &deps, &deadline, &last, &fixFor, &counters, &queued, &s.Started); err != nil {
		return s, err
	}
	s.Reason, s.LastReviewed, s.FixFor = reason.String, last.String, fixFor.String
	if deadline.Valid {
		t, err := time.Parse(TimeLayout, deadline.String)
		if err != nil {
			return s, fmt.Errorf("sched: step %s deadline: %w", s.ID, err)
		}
		s.Deadline = t
	}
	if queued.Valid {
		t, err := time.Parse(TimeLayout, queued.String)
		if err != nil {
			return s, fmt.Errorf("sched: step %s queued_at: %w", s.ID, err)
		}
		s.QueuedAt = t
	}
	var cs map[string]int
	if err := json.Unmarshal([]byte(counters), &cs); err != nil {
		return s, err
	}
	s.TickErrors = cs["tick_errors"]
	if err := json.Unmarshal([]byte(acc), &s.Acceptance); err != nil {
		return s, err
	}
	return s, json.Unmarshal([]byte(deps), &s.DependsOn)
}

// SingleStep computes the guard single_step: the requirement has exactly one
// work step, it is done, and there is no fix step (S29/S30).
func SingleStep(all []Step) string {
	work, done := 0, 0
	for _, o := range all {
		if o.Type == "integrate" || o.State == "dropped" {
			continue
		}
		if o.Type == "fix" {
			return "many"
		}
		work++
		if o.State == "done" {
			done++
		}
	}
	if work == 1 && done == 1 {
		return "one"
	}
	return "many"
}
