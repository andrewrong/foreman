package server

import (
	"context"
	"database/sql"
	"encoding/json"
)

// fillLastModels sets LastRole and LastModels of each requirement from its
// latest ended Run that reported models (D-586; program Runs have none): the model ids its result named, which
// may differ from the alias the role config names. A Run without the field
// leaves them empty.
func fillLastModels(ctx context.Context, tx *sql.Tx, reqs []Req) error {
	for i := range reqs {
		var role string
		var raw sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT role, json_extract(usage, '$.models') FROM runs
			WHERE req_id = ? AND status = 'ended' AND json_extract(usage, '$.models') IS NOT NULL ORDER BY ended_at DESC, id DESC LIMIT 1`, reqs[i].ID).Scan(&role, &raw)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return err
		}
		var models []string
		if raw.Valid && json.Unmarshal([]byte(raw.String), &models) == nil && len(models) > 0 {
			reqs[i].LastRole, reqs[i].LastModels = role, models
		}
	}
	return nil
}
