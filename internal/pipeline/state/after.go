package state

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// SetAfter replaces the prerequisite list of a requirement (D-188). Validation
// is the caller's (lifecycle); this only writes.
func (e *Engine) SetAfter(ctx context.Context, db *sqlite.DB, reqID string, after []model.After) error {
	return db.Write(ctx, func(tx *sql.Tx) error { return e.SetAfterTx(ctx, tx, reqID, after) })
}

// SetAfterTx is SetAfter inside the caller's write transaction, so that the
// caller can validate and write in one transaction (two requests adding
// A after B and B after A at once cannot both pass the cycle check).
func (e *Engine) SetAfterTx(ctx context.Context, tx *sql.Tx, reqID string, after []model.After) error {
	res, err := tx.ExecContext(ctx, `UPDATE requirements SET after = ? WHERE id = ?`, jsonText(orEmpty(after)), reqID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("需求 %s 不存在", reqID)
	}
	return nil
}
