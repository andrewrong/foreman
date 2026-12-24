package bpapply

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint/fx"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// swapPartSpec makes the requirement's spec describe the part the machine has
// just advanced to (D-593): the top-level fields become that part's, the list
// of parts stays. Every reader of the spec (the coder's brief, the reviewer,
// the overlap check) then sees the part being built without knowing about
// bundles.
func swapPartSpec(ctx context.Context, tx *sql.Tx, reqID string, idx int) error {
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT spec FROM requirements WHERE id = ?`, reqID).Scan(&raw); err != nil {
		return fmt.Errorf("swap_part_spec %s: %w", reqID, err)
	}
	var sp model.Spec
	if err := json.Unmarshal([]byte(raw), &sp); err != nil {
		return fmt.Errorf("swap_part_spec %s: %w", reqID, err)
	}
	if idx < 0 || idx >= len(sp.Parts) {
		return fmt.Errorf("swap_part_spec %s: part %d of %d", reqID, idx, len(sp.Parts))
	}
	return writePartSpec(ctx, tx, reqID, sp.Parts, idx)
}

// writePartSpec stores parts[idx] as the top-level spec, with all the parts
// hung under it.
func writePartSpec(ctx context.Context, tx *sql.Tx, reqID string, parts []model.Spec, idx int) error {
	top := parts[idx]
	top.Parts = parts
	out, err := json.Marshal(top)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE requirements SET spec = ? WHERE id = ?`, string(out), reqID)
	return err
}

// RevisablePart is the index of the part a bundle was handed back on, and
// whether reqID is a bundle that can take a resubmit now: handed off to the
// requirement window (handoff_class requirement, D-454, D-593 5).
func (b *Blueprint) RevisablePart(ctx context.Context, reqID string) (int, bool) {
	if b == nil {
		return 0, false
	}
	var m blueprint.Machine
	err := b.DB.Read(ctx, func(tx *sql.Tx) (e error) { m, e = fx.Load(ctx, tx, reqID); return e })
	if err != nil || !revisable(m) {
		return 0, false
	}
	return m.PartIdx, true
}

// revisable is whether a machine is a bundle handed back to the requirement
// window.
func revisable(m blueprint.Machine) bool {
	return m.PartsTotal > 0 && m.State == "handed_off" && m.HandoffClass == "requirement"
}

// ReviseBundle is the window's resubmit of a handed-back bundle (D-593 5): the
// parts from the one that was blocked onward are replaced by parts, the
// finished ones stay, the spec top level becomes the part being built again,
// and the requirement goes on from its branch as `foreman continue` with an
// unchanged branch would send it. All in one transaction.
func (b *Blueprint) ReviseBundle(ctx context.Context, reqID string, parts []model.Spec) error {
	var m blueprint.Machine
	var raw string
	err := b.DB.Read(ctx, func(tx *sql.Tx) (e error) {
		if m, e = fx.Load(ctx, tx, reqID); e != nil {
			return e
		}
		return tx.QueryRowContext(ctx, `SELECT spec FROM requirements WHERE id = ?`, reqID).Scan(&raw)
	})
	if err != nil {
		return err
	}
	if !revisable(m) || len(parts) == 0 {
		return fmt.Errorf("revise bundle %s: %w", reqID, ErrNotHandedOff)
	}
	var sp model.Spec
	if err := json.Unmarshal([]byte(raw), &sp); err != nil {
		return fmt.Errorf("revise bundle %s: %w", reqID, err)
	}
	if m.PartIdx > len(sp.Parts) {
		return fmt.Errorf("revise bundle %s: part %d of %d", reqID, m.PartIdx, len(sp.Parts))
	}
	all := append(append([]model.Spec{}, sp.Parts[:m.PartIdx]...), parts...)
	_, err = b.ApplyWith(ctx, reqID, blueprint.Event{Name: "owner_continue", Head: m.HandoffHead}, func(tx *sql.Tx) error {
		if err := fx.SetPartsTotal(ctx, tx, reqID, len(all)); err != nil {
			return err
		}
		return writePartSpec(ctx, tx, reqID, all, m.PartIdx)
	})
	return err
}
