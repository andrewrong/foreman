package lifecycle

// The rescuer stage (hold=rescue, waiting(rescue)): which rescuer Runs are
// open, the requirement notebook a rescuer is told (protocol-run.yaml PF-CTX
// role_overrides.rescuer, D-112) and how its result becomes an event. The
// notebook is assembled here from stored rows, never written by a model; rows
// change only through the state package (C-01).

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/state/decide"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// maxNoteChars is how much of a Run's note the notebook keeps (D-112).
const maxNoteChars = 200

// RescuerRun is a pending or running rescuer Run with the work it is about.
type RescuerRun struct {
	ID, Model, ReqID string
	StepID           string // empty at requirement scope
	Scope            string // step | requirement
}

// OpenRescuerRuns lists the pending or running rescuer Runs that still have
// something to decide: a step-scoped Run whose step waits for the rescue, a
// requirement-scoped Run whose requirement is on hold=rescue. While a
// requirement is on hold=foreman nothing new starts (D-138 2): a step-scoped
// Run that is already running is still collected. wanted filters
// by requirement (the project is served).
func OpenRescuerRuns(ctx context.Context, db *sqlite.DB, wanted func(reqID string) bool) ([]RescuerRun, error) {
	var runs []RescuerRun
	err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT r.id, COALESCE(r.model, ''), r.req_id, COALESCE(r.step_id, ''), r.scope
			FROM runs r JOIN requirements q ON q.id = r.req_id LEFT JOIN steps s ON s.id = r.step_id
			WHERE r.role = 'rescuer' AND r.status IN ('pending', 'running') AND q.status = 'submitted'
			  AND ((r.scope = 'step' AND s.state = 'waiting' AND s.reason = 'rescue' AND (q.hold <> 'foreman' OR r.status = 'running')) OR (r.scope = 'requirement' AND q.hold = 'rescue'))
			ORDER BY q.priority, r.req_id, LENGTH(r.id), r.id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r RescuerRun
			if err := rows.Scan(&r.ID, &r.Model, &r.ReqID, &r.StepID, &r.Scope); err != nil {
				return err
			}
			if wanted(r.ReqID) {
				runs = append(runs, r)
			}
		}
		return rows.Err()
	})
	return runs, err
}

// RescueEvent is the event a rescuer Run's outcome sends to the state machine:
// rescue_decision for a valid decision, rescue_failed for anything else (a bad
// result or a failed session, S26, H11).
func RescueEvent(ev model.Event) state.Event {
	if ev.Name == model.EventRescueDecision {
		out := state.Event{Name: model.EventRescueDecision, Decision: ev.Decision, Guidance: ev.Guidance, Detail: ev.Detail, Defect: ev.Defect}
		if ev.Ask != nil {
			out.Ask = rescueAsk(ev.Ask)
		}
		return out
	}
	return state.Event{Name: model.EventRescueFailed, Detail: "rescuer failed (" + ev.Name + "): " + ev.Detail}
}

// RescueInput gathers the four sections of the notebook of run.
func RescueInput(ctx context.Context, db *sqlite.DB, run RescuerRun) (model.RescueInput, error) {
	in := model.RescueInput{RunID: run.ID, Scope: run.Scope, StepID: run.StepID}
	err := db.Read(ctx, func(tx *sql.Tx) error {
		g := notebook{ctx: ctx, tx: tx, run: run, in: &in}
		for _, f := range []func() error{g.requirement, g.steps, g.runs, g.findings, g.failure} {
			if err := f(); err != nil {
				return err
			}
		}
		return nil
	})
	return in, err
}

type notebook struct {
	ctx context.Context
	tx  *sql.Tx
	run RescuerRun
	in  *model.RescueInput
}

// scope is the SQL condition and argument that limit a table to the rescue's
// scope: one step, or the whole requirement.
func (g notebook) scope(stepCol string) (string, []any) {
	if g.run.Scope == "step" {
		return stepCol + " = ?", []any{g.run.StepID}
	}
	return "req_id = ?", []any{g.run.ReqID}
}

func (g notebook) requirement() error {
	var spec, counters, input string
	if err := g.tx.QueryRowContext(g.ctx, `SELECT q.spec, q.req_counters, r.input FROM requirements q, runs r
		WHERE q.id = ? AND r.id = ?`, g.run.ReqID, g.run.ID).Scan(&spec, &counters, &input); err != nil {
		return err
	}
	var sp model.Spec
	var reqCounters map[string]int
	for _, p := range []struct {
		text string
		dst  any
	}{{spec, &sp}, {counters, &reqCounters}, {input, &g.in.Triggers}} {
		if err := json.Unmarshal([]byte(p.text), p.dst); err != nil {
			return err
		}
	}
	g.in.Title, g.in.Goal, g.in.Outcome, g.in.Boundaries = sp.Title, sp.Goal, sp.Outcome, sp.Boundaries
	for _, name := range sortedKeys(reqCounters) {
		if limit, ok := decide.ReqCounterCap(name); ok {
			g.in.Counters = append(g.in.Counters, model.RescueCounter{Scope: "requirement", Name: name, Value: reqCounters[name], Cap: limit})
		}
	}
	return nil
}

func (g notebook) steps() error {
	rows, err := g.tx.QueryContext(g.ctx, `SELECT id, type, goal, state, stage, COALESCE(reason, ''), counters, acceptance
		FROM steps WHERE req_id = ? ORDER BY seq`, g.run.ReqID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var s model.RescueStep
		var counters, acceptance string
		if err := rows.Scan(&s.ID, &s.Type, &s.Goal, &s.State, &s.Stage, &s.Reason, &counters, &acceptance); err != nil {
			return err
		}
		g.in.Steps = append(g.in.Steps, s)
		var cs map[string]int
		if err := json.Unmarshal([]byte(counters), &cs); err != nil {
			return err
		}
		if g.run.Scope == "step" && s.ID != g.run.StepID {
			continue
		}
		for _, name := range sortedKeys(cs) {
			if limit, ok := decide.StepCounterCap(name); ok && cs[name] > 0 {
				g.in.Counters = append(g.in.Counters, model.RescueCounter{Scope: s.ID, Name: name, Value: cs[name], Cap: limit})
			}
		}
		if s.ID == g.run.StepID {
			var ids []string
			if err := json.Unmarshal([]byte(acceptance), &ids); err != nil {
				return err
			}
			for _, a := range g.in.Outcome {
				if slices.Contains(ids, a.ID) {
					g.in.StepAcceptance = append(g.in.StepAcceptance, a)
				}
			}
		}
	}
	return rows.Err()
}

// runs reads the ended coder and reviewer Runs in scope, and every earlier
// rescue of the requirement, oldest first. Run ids are r<base36 seq>, so
// length then text orders them.
func (g notebook) runs() error {
	cond, args := g.scope("step_id")
	rows, err := g.tx.QueryContext(g.ctx, `SELECT id, COALESCE(step_id, ''), role, COALESCE(model, ''), COALESCE(outcome, ''), COALESCE(note, '')
		FROM runs WHERE status = 'ended' AND ((role IN ('coder', 'reviewer') AND `+cond+`) OR (role = 'rescuer' AND req_id = ?))
		ORDER BY LENGTH(id), id`, append(args, g.run.ReqID)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r model.RescueRunLine
		if err := rows.Scan(&r.ID, &r.StepID, &r.Role, &r.Model, &r.Outcome, &r.Note); err != nil {
			return err
		}
		if utf8.RuneCountInString(r.Note) > maxNoteChars {
			r.Note = string([]rune(r.Note)[:maxNoteChars])
		}
		if r.Role == "rescuer" {
			g.in.Rescues = append(g.in.Rescues, r)
		} else {
			g.in.Runs = append(g.in.Runs, r)
		}
	}
	return rows.Err()
}

func (g notebook) findings() error {
	cond, args := g.scope("scope")
	rows, err := g.tx.QueryContext(g.ctx, `SELECT id, COALESCE(location, '{}'), problem FROM findings
		WHERE kind = 'review' AND severity = 'blocking' AND status = 'open' AND `+cond+`
		ORDER BY CAST(SUBSTR(id, 2) AS INTEGER)`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var f model.RescueFinding
		var loc string
		if err := rows.Scan(&f.ID, &loc, &f.Problem); err != nil {
			return err
		}
		var l struct {
			Path string `json:"path"`
			Line int    `json:"line"`
		}
		_ = json.Unmarshal([]byte(loc), &l)
		f.Location = l.Path
		if l.Line > 0 {
			f.Location += ":" + strconv.Itoa(l.Line)
		}
		g.in.Findings = append(g.in.Findings, f)
	}
	return rows.Err()
}

// failure reads the latest open check finding in scope.
func (g notebook) failure() error {
	cond, args := g.scope("scope")
	var f model.RescueFailure
	var tests, tail string
	hist, err := state.RequirementFailures(g.ctx, g.tx, g.run.ReqID)
	if err != nil {
		return err
	}
	for _, h := range hist {
		g.in.History = append(g.in.History, model.RescueFailureLine{ID: h.ID, StepID: h.StepID, Signature: h.Signature})
	}
	err = g.tx.QueryRowContext(g.ctx, `SELECT scope, failing_tests, log_tail FROM findings
		WHERE kind = 'check' AND status = 'open' AND `+cond+`
		ORDER BY CAST(SUBSTR(id, 2) AS INTEGER) DESC LIMIT 1`, args...).Scan(&f.StepID, &tests, &tail)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(tests), &f.FailingTests); err != nil {
		return err
	}
	f.LogTail = strings.TrimRight(tail, "\n")
	g.in.Failure = &f
	return nil
}

func sortedKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// rescueAsk turns the question a rescuer wrote into the content of the owner
// ask. It is raised under H1 (a decision for the owner): H5 and H7 asks are
// left to the development session and never reach the owner's chat (D-110 2).
// The old what/changes/checked fields get the situation, the effect of the
// recommended option and a pointer to the facts.
func rescueAsk(a *model.OwnerAsk) *state.AskContent {
	changes := "nothing changes until you answer"
	for _, o := range a.Options {
		if o.ID == a.Recommended {
			changes = "recommended " + o.Label + ": " + o.Effect
		}
	}
	return &state.AskContent{
		HItem: "H1", Category: a.Category, Title: a.Title, Situation: a.Situation,
		Options: a.Options, Recommended: a.Recommended, Facts: a.Facts, Inferred: a.Inferred,
		What: a.Title + ": " + a.Situation, Changes: changes,
		Checked: strconv.Itoa(len(a.Facts)) + " sourced facts, " + strconv.Itoa(len(a.Inferred)) + " inferred (rescuer)",
	}
}
