// Package toolver is the central tool version table (D-559): one locked version
// of each tool, and the available upgrade a newer release is recorded as. It
// installs nothing and files nothing.
package toolver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// Tools are the tools the table holds, in the order they are listed.
func Tools() []string {
	return []string{"go", "node", "python", "pnpm", "rust", "uv", "bun", "golangci-lint", "gitleaks"}
}

var safeVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

// Row is one tool of the table.
type Row struct {
	Tool    string
	Version string
	Prev    string // the version before the last change, empty if never changed
	Seen    time.Time
}

// Store keeps the table, the follow flags and the filed requirements in
// global.db.
type Store struct {
	db  *sqlite.DB
	clk clock.Clock
}

// NewStore returns the store over global.db.
func NewStore(db *sqlite.DB, clk clock.Clock) *Store { return &Store{db: db, clk: clk} }

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// Get is the table's version of tool, empty when there is none yet.
func (s *Store) Get(tool string) (string, error) {
	var v string
	err := s.db.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT version FROM tool_versions WHERE tool = ?`, tool).Scan(&v)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// Set records version as the table's version of tool. A changed version keeps
// the old one as Prev; the same version again only refreshes Seen.
func (s *Store) Set(tool, version string) error {
	if !slices.Contains(Tools(), tool) {
		return fmt.Errorf("toolver: %q is not a tool of the table", tool)
	}
	if !safeVersion.MatchString(version) {
		return fmt.Errorf("toolver: bad version %q for %s", version, tool)
	}
	return s.db.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO tool_versions(tool, version, prev_version, seen_at) VALUES (?, ?, '', ?)
			ON CONFLICT(tool) DO UPDATE SET
				prev_version = CASE WHEN version <> excluded.version THEN version ELSE prev_version END,
				version = excluded.version, seen_at = excluded.seen_at`, tool, version, stamp(s.clk.Now()))
		if err != nil {
			return err
		}
		// The locked version reaching the available one ends its availability.
		_, err = tx.Exec(`DELETE FROM meta WHERE key = ? AND json_extract(value, '$.version') = ?`, availableKey(tool), version)
		return err
	})
}

// List is every row of the table, in the order of Tools.
func (s *Store) List() ([]Row, error) {
	var out []Row
	err := s.db.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT tool, version, prev_version, seen_at FROM tool_versions`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r Row
			var seen string
			if err := rows.Scan(&r.Tool, &r.Version, &r.Prev, &seen); err != nil {
				return err
			}
			if r.Seen, err = time.Parse(time.RFC3339, seen); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	slices.SortFunc(out, func(a, b Row) int { return slices.Index(Tools(), a.Tool) - slices.Index(Tools(), b.Tool) })
	return out, err
}
