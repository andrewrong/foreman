package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Automatic backups (D-047 2). One backup set is a directory
// <backups>/auto-<UTC time>/ holding a consistent copy of each database. The
// set is built under auto-<time>.tmp and renamed into place, so a killed
// daemon leaves at most a temp directory, never a half set that counts. Only
// names of this exact pattern are ever listed, rotated or removed: manual
// backups the owner keeps in the same directory are never touched.

const (
	backupPrefix = "auto-"
	backupLayout = "20060102T150405Z"
	backupTmpExt = ".tmp"
	// BackupKeep is how many backup sets are kept (D-047 2).
	BackupKeep = 7
	// BackupEvery is the period between backup sets (D-047 2).
	BackupEvery = time.Hour
)

var (
	setName = regexp.MustCompile(`^auto-\d{8}T\d{6}Z$`)
	tmpName = regexp.MustCompile(`^auto-\d{8}T\d{6}Z\.tmp$`)
)

// BackupSets lists the complete backup sets under dir, oldest first.
func BackupSets(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if e.Type().IsDir() && setName.MatchString(e.Name()) {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out) // the UTC time in the name sorts chronologically
	return out, nil
}

func setTime(name string) (time.Time, error) {
	return time.ParseInLocation(backupLayout, strings.TrimPrefix(name, backupPrefix), time.UTC)
}

// BackupDue reports whether the newest backup set under dir that is not after
// now is at least every old (or there is none). The age comes from the set's
// name, so a daemon restarted every few minutes does not make a set each time.
// Sets dated in the future (the clock was set back) are ignored here.
func BackupDue(dir string, now time.Time, every time.Duration) (bool, error) {
	sets, err := BackupSets(dir)
	if err != nil {
		return false, err
	}
	for i := len(sets) - 1; i >= 0; i-- {
		at, err := setTime(sets[i])
		if err != nil || at.After(now) {
			continue
		}
		return now.Sub(at) >= every, nil
	}
	return true, nil
}

// Backup writes one backup set of the three databases into dir (created if
// missing) and then keeps only the newest keep sets. Per database it runs a
// PASSIVE wal_checkpoint (a busy one is not an error) and VACUUM INTO on the
// read connection, which does not hold the write path. On any failure the
// temp directory is removed and the existing sets are left alone. Leftover
// temp directories of earlier, killed runs are removed first. It returns the
// name of the new set.
func (s *Stores) Backup(ctx context.Context, dir string, now time.Time, keep int) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if ents, err := os.ReadDir(dir); err == nil {
		for _, e := range ents {
			if e.Type().IsDir() && tmpName.MatchString(e.Name()) {
				_ = os.RemoveAll(filepath.Join(dir, e.Name()))
			}
		}
	}
	name := backupPrefix + now.UTC().Format(backupLayout)
	tmp := filepath.Join(dir, name+backupTmpExt)
	if err := os.Mkdir(tmp, 0o700); err != nil {
		return "", err
	}
	for _, d := range []*DB{s.Global, s.Work, s.CI} {
		if err := d.backupTo(ctx, filepath.Join(tmp, filepath.Base(d.path))); err != nil {
			_ = os.RemoveAll(tmp)
			return "", fmt.Errorf("backup %s: %w", filepath.Base(d.path), err)
		}
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		_ = os.RemoveAll(tmp)
		return "", err
	}
	sets, err := BackupSets(dir)
	if err != nil {
		return name, fmt.Errorf("backup rotation: %w", err)
	}
	excess := len(sets) - keep
	for _, old := range sets { // oldest first; the set just written is never removed
		if excess <= 0 {
			break
		}
		if old == name {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, old)); err != nil {
			return name, fmt.Errorf("backup rotation: %w", err)
		}
		excess--
	}
	return name, nil
}

// backupTo copies the database to dst: a passive checkpoint, VACUUM INTO on
// a read-only connection, then an integrity check of the copy.
func (d *DB) backupTo(ctx context.Context, dst string) error {
	var busy, logFrames, done int
	// PASSIVE never waits for readers or writers; busy=1 just means some
	// frames stayed in the WAL, which VACUUM INTO reads anyway.
	if err := d.writer.QueryRowContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`).Scan(&busy, &logFrames, &done); err != nil {
		return fmt.Errorf("checkpoint: %w", err)
	}
	if err := d.vacuumInto(ctx, dst); err != nil {
		return fmt.Errorf("vacuum into: %w", err)
	}
	if err := os.Chmod(dst, 0o600); err != nil {
		return err
	}
	return checkCopy(ctx, dst)
}

// vacuumInto copies the database to dst on a short-lived mode=ro connection:
// it reads a WAL snapshot, so it never blocks the writer (query_only, which
// the read pool sets, refuses VACUUM INTO).
func (d *DB) vacuumInto(ctx context.Context, dst string) error {
	q := url.Values{}
	q.Add("mode", "ro")
	q.Add("_pragma", "busy_timeout(5000)")
	db, err := sql.Open("sqlite", "file:"+d.path+"?"+q.Encode())
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.ExecContext(ctx, `VACUUM INTO `+quoteSQL(dst))
	return err
}

func quoteSQL(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// checkCopy opens the copy read-only and runs integrity_check on it.
func checkCopy(ctx context.Context, path string) error {
	q := url.Values{}
	q.Add("mode", "ro")
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return err
	}
	defer db.Close()
	var res string
	if err := db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&res); err != nil {
		return fmt.Errorf("check copy: %w", err)
	}
	if res != "ok" {
		return fmt.Errorf("check copy: %s", res)
	}
	return nil
}
