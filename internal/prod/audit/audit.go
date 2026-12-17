// Package audit records every foreman prod call in work.db (D-335, PR-15,
// PR-16). A row holds who asked, what was asked and how it ended, never the
// content that was returned.
package audit

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"time"

	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// MaxSQLText is how much of a statement is kept in ArgsDigest.
const MaxSQLText = 2048

const timeLayout = "2006-01-02T15:04:05.000000000Z07:00"

// Entry is one audited call.
type Entry struct {
	TS         time.Time
	Caller     string // run:<id> or window:<name>
	Project    string
	Tool       string // list | log | sql | http | shot | audit
	Target     string // service, database or http name
	ArgsDigest string
	Access     string // ro | rw | -
	Rows       int
	Truncated  bool
	Redactions int
	DurationMS int64
	Result     string // ok | denied | error | timeout
	Reason     string // failure reason code; empty on ok
}

// Store reads and writes prod_audit.
type Store struct{ db *sqlite.DB }

// New wraps work.db.
func New(db *sqlite.DB) *Store { return &Store{db: db} }

// SQLDigest is the audited form of an already redacted statement: its first
// MaxSQLText bytes, then the sha256 of the whole text.
func SQLDigest(redacted string) string {
	sum := sha256.Sum256([]byte(redacted))
	text := redacted
	if len(text) > MaxSQLText {
		text = text[:MaxSQLText]
	}
	return text + " sha256=" + hex.EncodeToString(sum[:])
}

// Record appends e.
func (s *Store) Record(ctx context.Context, e Entry) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO prod_audit
			(ts, caller, project, tool, target, args_digest, access, rows, truncated, redactions, duration_ms, result, reason)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			e.TS.UTC().Format(timeLayout), e.Caller, e.Project, e.Tool, e.Target, e.ArgsDigest, orDash(e.Access),
			e.Rows, b2i(e.Truncated), e.Redactions, e.DurationMS, e.Result, e.Reason)
		return err
	})
}

// List returns the project's rows at or after since (zero: all), oldest first.
func (s *Store) List(ctx context.Context, project string, since time.Time) ([]Entry, error) {
	from := ""
	if !since.IsZero() {
		from = since.UTC().Format(timeLayout)
	}
	var out []Entry
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT ts, caller, project, tool, target, args_digest, access, rows,
			truncated, redactions, duration_ms, result, reason FROM prod_audit
			WHERE project = ? AND ts >= ? ORDER BY ts, id`, project, from)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e Entry
			var ts string
			var trunc int
			if err := rows.Scan(&ts, &e.Caller, &e.Project, &e.Tool, &e.Target, &e.ArgsDigest, &e.Access,
				&e.Rows, &trunc, &e.Redactions, &e.DurationMS, &e.Result, &e.Reason); err != nil {
				return err
			}
			if e.TS, err = time.Parse(timeLayout, ts); err != nil {
				return err
			}
			e.Truncated = trunc != 0
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
