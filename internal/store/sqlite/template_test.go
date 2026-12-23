package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// schemaOf is everything a migrated database is made of, minus applied_at.
func schemaOf(t *testing.T, s *Stores) string {
	t.Helper()
	var out []string
	for _, db := range []*DB{s.Global, s.Work, s.CI} {
		err := db.Read(context.Background(), func(tx *sql.Tx) error {
			for _, q := range []string{`SELECT type, name, sql FROM sqlite_master ORDER BY name`, `SELECT 'migration', version, '' FROM schema_migrations ORDER BY version`} {
				rows, err := tx.Query(q)
				if err != nil {
					return err
				}
				for rows.Next() {
					var a, b, c any
					if err := rows.Scan(&a, &b, &c); err != nil {
						return err
					}
					out = append(out, fmt.Sprint(a, b, c))
				}
				if err := rows.Close(); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return strings.Join(out, "\n")
}

func TestOpenSeededMatchesFreshOpen(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Unix(1_700_000_000, 0))
	fresh := openStores(t, t.TempDir())
	want := schemaOf(t, fresh)
	_ = fresh.Close()

	if code := WithTemplate(func() int {
		dir := t.TempDir()
		s, err := Open(ctx, dir, clk)
		if err != nil {
			t.Error(err)
			return 1
		}
		if got := schemaOf(t, s); got != want {
			t.Errorf("templated schema differs from a fresh Open:\n%s\nwant:\n%s", got, want)
		}
		if err := s.Work.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec(`CREATE TABLE marker(x)`); return err }); err != nil {
			t.Error(err)
		}
		_ = s.Close()
		s, err = Open(ctx, dir, clk) // a reopened directory keeps its data
		if err != nil {
			t.Error(err)
			return 1
		}
		defer s.Close()
		if !strings.Contains(schemaOf(t, s), "marker") {
			t.Error("reopening a templated directory discarded its data")
		}
		return 0
	}); code != 0 {
		t.Fatalf("exit code %d", code)
	}

	s, err := Open(ctx, t.TempDir(), clk) // outside WithTemplate it is a plain Open
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := schemaOf(t, s); got != want {
		t.Errorf("plain fallback schema differs:\n%s", got)
	}
}

// A composed daemon opens its stores with OpenWait; under WithTemplate a fresh
// directory must come from the migrated copy (applied_at is the template's
// stamp), not be migrated again, while a directory that has a database keeps it.
func TestOpenWaitSeedsFreshDirFromTemplate(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Unix(1_700_000_000, 0))
	appliedAt := func(s *Stores) string {
		var at string
		err := s.Global.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRow(`SELECT applied_at FROM schema_migrations ORDER BY version LIMIT 1`).Scan(&at)
		})
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	if code := WithTemplate(func() int {
		dir := t.TempDir()
		s, err := OpenWait(ctx, dir, clk, LockWait{})
		if err != nil {
			t.Error(err)
			return 1
		}
		if got := appliedAt(s); !strings.HasPrefix(got, "2027-01-15") {
			t.Errorf("fresh dir migrated again: applied_at %s, want the template's stamp", got)
		}
		_ = s.Close()
		return 0
	}); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	s, err := OpenWait(ctx, t.TempDir(), clk, LockWait{}) // no template: migrated on clk
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := appliedAt(s); !strings.HasPrefix(got, "2023-11-14") {
		t.Fatalf("plain open applied_at %s, want clk's date", got)
	}
}
