// Package toolver is the central tool version table (D-535): one version of
// each tool for every managed project, and the program that files a
// requirement when a following project's mise.toml differs from it.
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

// Table is what the release detector codes against (D-536).
type Table interface {
	// Get is the table's version of tool, empty when there is none yet.
	Get(tool string) (string, error)
	// Set records version as the table's version of tool.
	Set(tool, version string) error
}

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

var _ Table = (*Store)(nil)

// NewStore returns the store over global.db.
func NewStore(db *sqlite.DB, clk clock.Clock) *Store { return &Store{db: db, clk: clk} }

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// Get implements Table.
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

// Set implements Table. A changed version keeps the old one as Prev; the same
// version again only refreshes Seen.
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

// Following reports whether project follows the table; decided is false for a
// project with no row (undecided: nothing is filed for it).
func (s *Store) Following(project string) (follow, decided bool, err error) {
	var f int
	err = s.db.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT follow FROM tool_follow WHERE project = ?`, project).Scan(&f)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	return f == 1, err == nil, err
}

// SetFollow records the owner's decision for project.
func (s *Store) SetFollow(project string, follow bool) error {
	f := 0
	if follow {
		f = 1
	}
	return s.db.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO tool_follow(project, follow) VALUES (?, ?) ON CONFLICT(project) DO UPDATE SET follow = excluded.follow`, project, f)
		return err
	})
}

// filing is one requirement filed for a project.
type filing struct {
	id     int64
	reqID  string
	target string
	filed  time.Time
	ended  time.Time // zero while not seen ended
	noted  bool
}

func (s *Store) record(ctx context.Context, project, reqID, target string) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO tool_requests(project, req_id, target, filed_at) VALUES (?, ?, ?, ?)`, project, reqID, target, stamp(s.clk.Now()))
		return err
	})
}

// filings are the project's filings, newest first.
func (s *Store) filings(ctx context.Context, project string) ([]filing, error) {
	var out []filing
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT id, req_id, target, filed_at, COALESCE(ended_at, ''), noted FROM tool_requests WHERE project = ? ORDER BY id DESC`, project)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var f filing
			var filed, ended string
			var noted int
			if err := rows.Scan(&f.id, &f.reqID, &f.target, &filed, &ended, &noted); err != nil {
				return err
			}
			if f.filed, err = time.Parse(time.RFC3339, filed); err != nil {
				return err
			}
			if ended != "" {
				if f.ended, err = time.Parse(time.RFC3339, ended); err != nil {
					return err
				}
			}
			f.noted = noted == 1
			out = append(out, f)
		}
		return rows.Err()
	})
	return out, err
}

func (s *Store) markEnded(ctx context.Context, id int64) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE tool_requests SET ended_at = ? WHERE id = ? AND ended_at IS NULL`, stamp(s.clk.Now()), id)
		return err
	})
}

func (s *Store) markNoted(ctx context.Context, id int64) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE tool_requests SET noted = 1 WHERE id = ?`, id)
		return err
	})
}
