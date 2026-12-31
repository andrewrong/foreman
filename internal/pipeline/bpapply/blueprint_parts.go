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
// hung under it. Retry guidance was given for the text it replaces, so it goes
// with it (D-713); handoffs.reason keeps the record.
func writePartSpec(ctx context.Context, tx *sql.Tx, reqID string, parts []model.Spec, idx int) error {
	top := parts[idx]
	top.Parts = parts
	out, err := json.Marshal(top)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE requirements SET spec = ?, guidance = NULL, guidance_at = NULL WHERE id = ?`, string(out), reqID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE asks SET guidance = NULL WHERE req_id = ?`, reqID)
	return err
}

// RevisablePart is the index of the part a bundle was handed back on, and
// whether reqID is a bundle that can take a resubmit now (Machine.Revisable).
// When it cannot, or the draft is no bundle, why says what the requirement is
// doing and what the window can do.
func (b *Blueprint) RevisablePart(ctx context.Context, reqID string) (idx int, ok bool, why string) {
	if b == nil {
		return 0, false, ""
	}
	var m blueprint.Machine
	err := b.DB.Read(ctx, func(tx *sql.Tx) (e error) { m, e = fx.Load(ctx, tx, reqID); return e })
	if err != nil {
		return 0, false, ""
	}
	at := "state " + m.State
	if m.State == blueprint.HandedOff {
		at += fmt.Sprintf(", handoff_class %s from %s", m.HandoffClass, m.HandoffFrom)
	}
	if m.Revisable() {
		return m.PartIdx, true, fmt.Sprintf("%s: it takes a bundle draft (parts) holding only the parts from part %d on", at, m.PartIdx+1)
	}
	return 0, false, at + ": only a bundle handed off on its requirement or because its review repair rounds ran out takes its remaining parts again; otherwise leave this requirement to its hand-off or cancel and submit under a new req_id"
}

// ReviseBundle is the window's resubmit of a handed-back bundle (D-593 5): the
// parts from the one that was blocked onward are replaced by parts, the
// finished ones stay, the spec top level becomes the part being built again,
// and the requirement goes on from its branch in a new session with fresh
// repair rounds (D-713). All in one transaction.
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
	if !m.Revisable() || len(parts) == 0 {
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
	_, err = b.ApplyWith(ctx, reqID, blueprint.Event{Name: "owner_revise"}, func(tx *sql.Tx) error {
		if err := fx.SetPartsTotal(ctx, tx, reqID, len(all)); err != nil {
			return err
		}
		return writePartSpec(ctx, tx, reqID, all, m.PartIdx)
	})
	return err
}
