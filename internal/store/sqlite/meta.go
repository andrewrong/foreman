package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// LoadMeta decodes the JSON kept under key into v; v is untouched when there is
// none.
func (d *DB) LoadMeta(ctx context.Context, key string, v any) error {
	var s string
	err := d.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&s)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(s), v)
}

// SaveMeta keeps v as JSON under key.
func (d *DB) SaveMeta(ctx context.Context, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return d.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO meta (key,value) VALUES (?,?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, string(b))
		return err
	})
}
