package state

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/migrate"
)

// TestWorkMigrationAllowsForemanHold applies the work
// migrations up to 0006 on a database with foreign keys enforced (as in
// production) and rows in requirements and in tables that reference it, then
// the 0007 schema edit: every row is kept, the foreign keys still hold, both
// partial indexes still exist, the database passes integrity_check, and hold
// accepts foreman, also on a fresh connection to the file.
func TestWorkMigrationAllowsForemanHold(t *testing.T) {
	ctx := context.Background()
	dsn := "file:" + filepath.Join(t.TempDir(), "w.db") + "?_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	all, err := migrate.FS(migrate.Work)
	if err != nil {
		t.Fatal(err)
	}
	before := fstest.MapFS{}
	for _, name := range []string{"0001_meta.sql", "0002_entities.sql", "0003_intake.sql", "0004_run_note.sql", "0005_tracked_done.sql", "0006_ask_structured.sql"} {
		raw, err := fs.ReadFile(all, name)
		if err != nil {
			t.Fatal(err)
		}
		before[name] = &fstest.MapFile{Data: raw}
	}
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	if err := migrate.Apply(ctx, db, before, clk); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO requirements (id, kind, source, priority, spec_version, spec, branch, hold, size)
			VALUES ('R-p-1', 'feature', 'owner', 'P2', 1, '{}', 'foreman/R-p-1', 'owner', 's'),
			       ('R-p-2', 'bug', 'owner', 'P1', 1, '{}', 'foreman/R-p-2', 'none', 'm')`,
		`INSERT INTO asks (id, req_id, h_item, subject, what, changes, checked, options, recommended, status, sent_at, deadline)
			VALUES ('Q-p-1', 'R-p-1', 'H5', 'R-p-1', 'w', 'c', 'k', '[{"id":"a"},{"id":"b"}]', 'a', 'open', 't', 't')`,
		`INSERT INTO tracked_done (req_id, sha, committed_at) VALUES ('R-p-2', 'abc', 't')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := migrate.Apply(ctx, db, all, clk); err != nil {
		t.Fatalf("0007: %v", err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM requirements`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("requirements rows = %d, %v", n, err)
	}
	for _, tbl := range []string{"asks", "tracked_done"} {
		if err := db.QueryRow(`SELECT COUNT(*) FROM ` + tbl).Scan(&n); err != nil || n != 1 {
			t.Fatalf("%s rows = %d, %v", tbl, n, err)
		}
	}
	rows, err := db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	if rows.Next() {
		t.Fatal("foreign_key_check reports a violation after the rebuild")
	}
	rows.Close()
	// a row that leaves the defaulted columns out: the edited table text must
	// still carry the defaults (an edit at the wrong offset once dropped one)
	if _, err := db.Exec(`INSERT INTO requirements (id, kind, source, priority, spec_version, spec, branch, size)
		VALUES ('R-p-3', 'chore', 'owner', 'P3', 1, '{}', 'foreman/R-p-3', 's')`); err != nil {
		t.Fatalf("insert after the migration: %v", err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name IN ('requirements_hold', 'requirements_pending_run')`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("partial indexes = %d, %v", n, err)
	}
	var ok string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&ok); err != nil || ok != "ok" {
		t.Fatalf("integrity_check = %q, %v", ok, err)
	}
	fresh, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fresh.Close() })
	if _, err := fresh.Exec(`UPDATE requirements SET hold = 'foreman' WHERE id = 'R-p-2'`); err != nil {
		t.Fatalf("hold=foreman refused on a fresh connection: %v", err)
	}
	if _, err := db.Exec(`UPDATE requirements SET hold = 'foreman', foreman_defect = '{"reason":"r"}' WHERE id = 'R-p-1'`); err != nil {
		t.Fatalf("hold=foreman refused: %v", err)
	}
	if _, err := db.Exec(`UPDATE requirements SET hold = 'limbo' WHERE id = 'R-p-1'`); err == nil {
		t.Fatal("hold=limbo accepted: the CHECK is gone")
	}
	if _, err := db.Exec(`INSERT INTO asks (id, req_id, h_item, subject, what, changes, checked, options, recommended, sent_at, deadline)
		VALUES ('Q-p-2', 'R-nope', 'H1', 's', 'w', 'c', 'k', '[{"id":"a"},{"id":"b"}]', 'a', 't', 't')`); err == nil {
		t.Fatal("foreign key to requirements is not enforced after the rebuild")
	}
}
