package rows

import (
	"context"
	"database/sql"

	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
)

// MergedPrereqs lists the merged `after` prerequisites of reqID in the order the
// requirement names them, each with the commit it merged as on the default
// branch ("" when unknown) (D-512).
func MergedPrereqs(ctx context.Context, tx *sql.Tx, reqID string) ([]Prereq, error) {
	ps, err := lifecycle.PrereqStates(ctx, tx, reqID)
	if err != nil {
		return nil, err
	}
	var out []Prereq
	for _, p := range ps {
		if !p.Satisfied() {
			continue
		}
		var sha string
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT merge_sha FROM req_live WHERE req_id = ?), '')`, p.ID).Scan(&sha); err != nil {
			return nil, err
		}
		out = append(out, Prereq{ID: p.ID, SHA: sha})
	}
	return out, nil
}
