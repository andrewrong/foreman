package app

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// refuseLiveLegacy fails the start while a legacy-flow requirement is still
// running: the legacy runtime is gone, so nothing would drive it (D-260).
// Terminal means no hold, every step done or dropped, every PR merged or closed.
func refuseLiveLegacy(ctx context.Context, db *sqlite.DB) error {
	var ids []string
	err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT r.id FROM requirements r
			WHERE r.flow = 'legacy' AND r.status = 'submitted' AND (r.hold <> 'none'
			  OR EXISTS (SELECT 1 FROM steps s WHERE s.req_id = r.id AND s.state NOT IN ('done', 'dropped'))
			  OR EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id AND p.state NOT IN ('merged', 'closed')))
			ORDER BY r.id LIMIT 10`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	if len(ids) > 0 {
		return fmt.Errorf("compose: legacy-flow requirements are not finished %v; the legacy flow was removed (D-260): finish or drop them with the previous release first", ids)
	}
	return nil
}
