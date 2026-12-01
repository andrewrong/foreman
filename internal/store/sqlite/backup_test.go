package sqlite

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// backupFixture is open stores with a probe row in work.db and a backups
// directory holding owner-made manual backups, unrelated names and the temp
// directory of a killed earlier run.
func backupFixture(t *testing.T) (*Stores, string) {
	t.Helper()
	home := t.TempDir()
	s := openStores(t, filepath.Join(home, "db"))
	t.Cleanup(func() { s.Close() })
	err := s.Work.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TABLE bk_probe (v TEXT); INSERT INTO bk_probe VALUES ('row-1')`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	bdir := filepath.Join(home, "backups")
	for _, p := range []string{"manual-2026-11-30/work.db", "work.db.bak", "auto-20200101T000000Z.tmp/work.db", "auto-old/work.db"} {
		full := filepath.Join(bdir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("owner data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return s, bdir
}

func start() time.Time { return time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC) }

func TestBackupRotation(t *testing.T) {
	ctx := context.Background()
	s, bdir := backupFixture(t)

	var last string
	for i := 0; i < 9; i++ {
		now := start().Add(time.Duration(i) * time.Hour)
		due, err := BackupDue(bdir, now, BackupEvery)
		if err != nil || !due {
			t.Fatalf("hour %d: due = %v, %v; want due", i, due, err)
		}
		if last, err = s.Backup(ctx, bdir, now, BackupKeep); err != nil {
			t.Fatalf("hour %d: Backup: %v", i, err)
		}
		if due, _ := BackupDue(bdir, now.Add(5*time.Minute), BackupEvery); due {
			t.Fatalf("hour %d: a restart 5 minutes later must not be due", i)
		}
	}
	sets, err := BackupSets(bdir)
	if err != nil {
		t.Fatal(err)
	}
	if len(sets) != BackupKeep || sets[0] != "auto-20261201T120000Z" || sets[len(sets)-1] != last {
		t.Fatalf("sets = %v, last %s; want the newest %d", sets, last, BackupKeep)
	}
	// Owner-made files and unrelated names survive; the killed run's temp
	// directory is gone.
	for _, p := range []string{"manual-2026-11-30/work.db", "work.db.bak", "auto-old/work.db"} {
		if b, err := os.ReadFile(filepath.Join(bdir, p)); err != nil || string(b) != "owner data" {
			t.Errorf("%s changed or removed: %q, %v", p, b, err)
		}
	}
	if _, err := os.Stat(filepath.Join(bdir, "auto-20200101T000000Z.tmp")); !os.IsNotExist(err) {
		t.Errorf("leftover temp directory still there: %v", err)
	}
	// Open the newest set: every database is intact and has the data.
	for _, name := range []string{"global.db", "work.db", "ci.db"} {
		db, err := sql.Open("sqlite", "file:"+filepath.Join(bdir, last, name)+"?mode=ro")
		if err != nil {
			t.Fatal(err)
		}
		var res string
		if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&res); err != nil || res != "ok" {
			t.Errorf("%s integrity_check = %q, %v", name, res, err)
		}
		if name == "work.db" {
			var v string
			if err := db.QueryRow(`SELECT v FROM bk_probe`).Scan(&v); err != nil || v != "row-1" {
				t.Errorf("backup work.db probe = %q, %v", v, err)
			}
		}
		db.Close()
	}
}

func TestBackupFailureKeepsLastGoodSet(t *testing.T) {
	ctx := context.Background()
	s, bdir := backupFixture(t)
	good, err := s.Backup(ctx, bdir, start(), BackupKeep)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CI.Close(); err != nil { // the third database fails after two were copied
		t.Fatal(err)
	}
	if _, err := s.Backup(ctx, bdir, start().Add(time.Hour), BackupKeep); err == nil {
		t.Fatal("Backup succeeded with a closed database")
	}
	sets, _ := BackupSets(bdir)
	if len(sets) != 1 || sets[0] != good {
		t.Fatalf("sets = %v, want only %s", sets, good)
	}
	if _, err := os.Stat(filepath.Join(bdir, good, "work.db")); err != nil {
		t.Errorf("last good set damaged: %v", err)
	}
	if _, err := os.Stat(filepath.Join(bdir, "auto-20261201T110000Z.tmp")); !os.IsNotExist(err) {
		t.Errorf("failed run left its temp directory: %v", err)
	}
}
