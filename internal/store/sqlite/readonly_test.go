package sqlite

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/store/migrate"
)

func TestOpenReadOnlyReadsWhileWriterHoldsLock(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s := openStores(t, dir)
	defer s.Close()
	err := s.Work.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO id_seq (name, next) VALUES ('x', 7)`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	ro, err := OpenReadOnly(dir, migrate.Work) // the daemon still holds the directory lock and WAL files
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer ro.Close()
	var next int
	err = ro.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT next FROM id_seq WHERE name = 'x'`).Scan(&next)
	})
	if err != nil || next != 7 {
		t.Fatalf("read: %d, %v", next, err)
	}
	if err := ro.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM id_seq`)
		return err
	}); err == nil {
		t.Fatal("a read-only DB accepted a write")
	}
}

func TestOpenReadOnlyNeverCreatesOrMigrates(t *testing.T) {
	dir := t.TempDir()
	if _, err := OpenReadOnly(dir, migrate.Work); err == nil {
		t.Fatal("opened a database that does not exist")
	}
	if _, err := os.Stat(filepath.Join(dir, "work.db")); !os.IsNotExist(err) {
		t.Fatalf("work.db was created: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, LockFile)); !os.IsNotExist(err) {
		t.Fatalf("lock file was created: %v", err)
	}
}
