package failure

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/andrewrong/foreman/internal/spec/model"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// Hygiene classifies the failing tests of this record by the D-320 signatures
// (D-323 S2).
func (r HealthRecord) Hygiene() model.Hygiene {
	h := stagecheck.ClassifyHygiene(r.LogTail, r.OK)
	h.Env = !r.OK && r.Env
	return h
}

// ReadHealthRecord reads the persisted health record of project without a
// Health instance (foreman config check). ok is false when there is none.
func ReadHealthRecord(ctx context.Context, db *sqlite.DB, project string) (HealthRecord, bool, error) {
	var raw string
	err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, healthKey(project)).Scan(&raw)
	})
	if err == sql.ErrNoRows {
		return HealthRecord{}, false, nil
	}
	if err != nil {
		return HealthRecord{}, false, err
	}
	var rec HealthRecord
	if json.Unmarshal([]byte(raw), &rec) != nil {
		return HealthRecord{}, false, nil
	}
	return rec, true, nil
}
