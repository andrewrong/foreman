// Package fx persists the blueprint machine (D-226): one JSON document per
// requirement in requirements.bp, read and written inside the caller's
// transaction. It is the only code that touches that column.
package fx

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// ErrWrongFlow is returned for a requirement that is not on the blueprint flow;
// nothing is written.
var ErrWrongFlow = errors.New("blueprint: requirement is not on the blueprint flow")

// ErrNoRequirement is returned for an unknown requirement id.
var ErrNoRequirement = errors.New("blueprint: no such requirement")

// Load reads the machine of a blueprint requirement. A blueprint requirement
// with no bp yet starts as a fresh draft.
func Load(ctx context.Context, tx *sql.Tx, reqID string) (blueprint.Machine, error) {
	var flow string
	var bp sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT flow, bp FROM requirements WHERE id = ?`, reqID).Scan(&flow, &bp)
	if errors.Is(err, sql.ErrNoRows) {
		return blueprint.Machine{}, fmt.Errorf("%w: %s", ErrNoRequirement, reqID)
	}
	if err != nil {
		return blueprint.Machine{}, err
	}
	if flow != "blueprint" {
		return blueprint.Machine{}, fmt.Errorf("%w: %s is %s", ErrWrongFlow, reqID, flow)
	}
	if !bp.Valid {
		return blueprint.New(), nil
	}
	var m blueprint.Machine
	if err := json.Unmarshal([]byte(bp.String), &m); err != nil {
		return blueprint.Machine{}, fmt.Errorf("blueprint: bp of %s: %w", reqID, err)
	}
	return m, nil
}

// save writes the machine. bp.due_at is not a machine field (lifecycle's setDue
// owns it): a transition (keepDue false) starts a new state and so clears it, a
// bookkeeping write such as AddCost (keepDue) must not drop the wait bound that
// the same transaction's transition just set (D-251).
func save(ctx context.Context, tx *sql.Tx, reqID string, m blueprint.Machine, keepDue bool) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	q := `UPDATE requirements SET bp = ? WHERE id = ? AND flow = 'blueprint'`
	if keepDue {
		// entered_at (lifecycle's setEntered, D-362 2) is kept the same way.
		q = `UPDATE requirements SET bp = json_set(CASE WHEN json_type(bp, '$.due_at') IS NULL THEN json(?1)
			ELSE json_set(?1, '$.due_at', json_extract(bp, '$.due_at')) END,
			'$.entered_at', COALESCE(json_extract(bp, '$.entered_at'), '')) WHERE id = ?2 AND flow = 'blueprint'`
	}
	_, err = tx.ExecContext(ctx, q, string(b), reqID)
	return err
}

// Launched stores on the requirement's machine that a process of its coder
// session started (blueprint.Machine.Launched).
func Launched(ctx context.Context, tx *sql.Tx, reqID, model, tier string, opus bool) error {
	m, err := Load(ctx, tx, reqID)
	if err != nil {
		return err
	}
	m.Launched(model, tier, opus)
	return save(ctx, tx, reqID, m, true)
}

// Apply decides ev for the requirement, checks inv1..inv13 on the result and
// stores the new machine, all in tx. An event outside the table, an invalid
// input or an invariant violation returns an error and writes nothing.
func Apply(ctx context.Context, tx *sql.Tx, reqID string, ev blueprint.Event) (blueprint.Outcome, error) {
	m, err := Load(ctx, tx, reqID)
	if err != nil {
		return blueprint.Outcome{}, err
	}
	out, err := blueprint.Decide(m, ev)
	if err != nil {
		return blueprint.Outcome{}, err
	}
	if err := blueprint.CheckInvariants(m, out); err != nil {
		return blueprint.Outcome{}, err
	}
	if err := save(ctx, tx, reqID, out.Machine, false); err != nil {
		return blueprint.Outcome{}, err
	}
	return out, nil
}

// Transition is the entry point for callers outside a transaction: it applies
// ev to the requirement in one write transaction. Legacy requirements are
// refused with ErrWrongFlow and keep going through state.Engine.
func Transition(ctx context.Context, db *sqlite.DB, reqID string, ev blueprint.Event) (out blueprint.Outcome, err error) {
	err = db.Write(ctx, func(tx *sql.Tx) (e error) {
		out, e = Apply(ctx, tx, reqID, ev)
		return e
	})
	return out, err
}
