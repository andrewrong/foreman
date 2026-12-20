package toolver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Available is the newest upstream release seen for a tool that the table does
// not hold (D-559): nothing is installed or locked for it until the owner asks.
type Available struct {
	Tool      string
	Version   string
	FirstSeen time.Time // when this version was first seen; a newer release starts a new record
}

// availableKey is the meta row of a tool's record. The record lives in global.db's
// meta table, not in a table of its own, so an older binary that is swapped back
// in still opens the database (it refuses one with a newer migration).
func availableKey(tool string) string { return "tool-available/" + tool }

type availableValue struct {
	Version   string `json:"version"`
	FirstSeen string `json:"first_seen"` // RFC 3339, UTC
}

// NoteAvailable records version as the tool's available release. The same
// version again changes nothing (the first-seen time stays); another one
// replaces the record.
func (s *Store) NoteAvailable(tool, version string) error {
	if !slices.Contains(Tools(), tool) {
		return fmt.Errorf("toolver: %q is not a tool of the table", tool)
	}
	if !safeVersion.MatchString(version) {
		return fmt.Errorf("toolver: bad version %q for %s", version, tool)
	}
	b, err := json.Marshal(availableValue{Version: version, FirstSeen: stamp(s.clk.Now())})
	if err != nil {
		return err
	}
	return s.db.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO meta(key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value
			WHERE json_extract(meta.value, '$.version') IS NOT json_extract(excluded.value, '$.version')`, availableKey(tool), string(b))
		return err
	})
}

// ClearAvailable removes the tool's record, if any.
func (s *Store) ClearAvailable(tool string) error {
	return s.db.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM meta WHERE key = ?`, availableKey(tool))
		return err
	})
}

// Available is the tool's available release; ok is false when there is none.
func (s *Store) Available(tool string) (a Available, ok bool, err error) {
	var raw string
	err = s.db.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT value FROM meta WHERE key = ?`, availableKey(tool)).Scan(&raw)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return Available{}, false, nil
	}
	if err != nil {
		return Available{}, false, err
	}
	var v availableValue
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return Available{}, false, fmt.Errorf("toolver: available record of %s: %w", tool, err)
	}
	first, err := time.Parse(time.RFC3339, v.FirstSeen)
	if err != nil {
		return Available{}, false, fmt.Errorf("toolver: available record of %s: %w", tool, err)
	}
	return Available{Tool: tool, Version: v.Version, FirstSeen: first}, true, nil
}
