package lifecycle

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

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
	next := sp.Parts[idx]
	next.Parts = sp.Parts
	b, err := json.Marshal(next)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE requirements SET spec = ? WHERE id = ?`, string(b), reqID)
	return err
}
