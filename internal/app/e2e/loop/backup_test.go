package loop

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// The resident loop writes a backup set of the three databases on its first
// tick, none on later ticks (or after a restart) until an hour has passed
// since the newest set, never touches the owner's own files in backups/, and
// removes a killed run's temp directory. A backup that cannot be written is
// logged and shown by status, the loop keeps ticking, and the last good set
// stays.
func TestServeBackupHourlyAndFailureIsolated(t *testing.T) {
	t.Parallel()
	s := NewScenarioSeeded(t, noSeed)
	bdir := app.BackupDir(s.Cfg.Home)
	manual := filepath.Join(bdir, "manual-before-upgrade", "work.db")
	stale := filepath.Join(bdir, "auto-20200101T000000Z.tmp", "work.db")
	for _, p := range []string{manual, stale} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("owner data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sets := func() []string {
		t.Helper()
		got, err := sqlite.BackupSets(bdir)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	sv := serve(t, s.App, s.Cfg, s.Clk, 10*time.Minute, nil)
	<-sv.ticks
	first := sets()
	if len(first) != 1 {
		t.Fatalf("sets after the first tick = %v, want one", first)
	}
	for _, name := range []string{"global.db", "work.db", "ci.db"} {
		db, err := sql.Open("sqlite", "file:"+filepath.Join(bdir, first[0], name)+"?mode=ro")
		if err != nil {
			t.Fatal(err)
		}
		var res string
		if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&res); err != nil || res != "ok" {
			t.Errorf("%s integrity_check = %q, %v", name, res, err)
		}
		db.Close()
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("killed run's temp directory still there: %v", err)
	}

	for i := 0; i < 5; i++ { // 50 minutes
		sv.step(10 * time.Minute)
	}
	if got := sets(); len(got) != 1 {
		t.Fatalf("sets after 50 minutes = %v, want still one", got)
	}
	sv.step(10 * time.Minute) // the newest set is now an hour old
	if got := sets(); len(got) != 2 {
		t.Fatalf("sets after an hour = %v, want two", got)
	}
	good := sets()

	// An unwritable backups directory: the next backup fails.
	if err := os.Chmod(bdir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(bdir, 0o700) })
	if f, err := os.CreateTemp(bdir, "probe"); err == nil { // running as root: the failure cannot be made
		f.Close()
		t.Skip("backups directory stays writable for this user")
	}
	for i := 0; i < 6; i++ {
		sv.step(10 * time.Minute) // the loop keeps ticking through the failure
	}
	if got := sets(); strings.Join(got, ",") != strings.Join(good, ",") {
		t.Fatalf("sets after a failed backup = %v, want %v", got, good)
	}
	if !strings.Contains(sv.out.String(), "backup:") {
		t.Errorf("no backup failure line in the log: %q", sv.out.String())
	}
	if lines := strings.Join(s.App.IssueLines(), "\n"); !strings.Contains(lines, "database backup") {
		t.Errorf("status issue lines do not show the failed backup: %q", lines)
	}
	if err := os.Chmod(bdir, 0o700); err != nil {
		t.Fatal(err)
	}
	sv.step(10 * time.Minute) // past the retry pause: it works again
	if got := sets(); len(got) != 3 {
		t.Fatalf("sets after the disk recovered = %v, want three", got)
	}
	if b, err := os.ReadFile(manual); err != nil || string(b) != "owner data" {
		t.Errorf("manual backup changed: %q, %v", b, err)
	}
	sv.stop()
}

// After the clock was set back the newest sets are dated in the future. The
// loop makes exactly one new set within the hour (not one per tick), and
// rotation keeps that set although its name sorts oldest.
func TestServeBackupClockSetBack(t *testing.T) {
	t.Parallel()
	s := NewScenarioSeeded(t, noSeed)
	bdir := app.BackupDir(s.Cfg.Home)
	for d := 1; d <= sqlite.BackupKeep; d++ {
		name := "auto-2099010" + string(rune('0'+d)) + "T000000Z"
		if err := os.MkdirAll(filepath.Join(bdir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	sv := serve(t, s.App, s.Cfg, s.Clk, 10*time.Minute, nil)
	<-sv.ticks
	for i := 0; i < 4; i++ {
		sv.step(10 * time.Minute)
	}
	sv.stop()
	sets, err := sqlite.BackupSets(bdir)
	if err != nil {
		t.Fatal(err)
	}
	var fresh []string
	for _, n := range sets {
		if !strings.HasPrefix(n, "auto-2099") {
			fresh = append(fresh, n)
		}
	}
	if len(fresh) != 1 || len(sets) != sqlite.BackupKeep {
		t.Fatalf("sets = %v, want one new set among %d", sets, sqlite.BackupKeep)
	}
	if _, err := os.Stat(filepath.Join(bdir, fresh[0], "work.db")); err != nil {
		t.Errorf("the new set is not intact: %v", err)
	}
}
