package sqlite

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// templateEnv names the directory of migrated database files that
// Open copies from; WithTemplate sets it.
const templateEnv = "FOREMAN_SQLITE_TEMPLATE"

// WithTemplate is for a test binary's TestMain: it migrates a database
// directory once, runs run (m.Run) with Open using it, and removes it.
// Migrating three files costs ~100ms (several times that under -race on a small
// CI runner), which adds up in a package that opens a database per test.
func WithTemplate(run func() int) int {
	dir, err := os.MkdirTemp("", "dbtemplate")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	s, err := Open(context.Background(), dir, clock.NewFake(time.Unix(1_800_000_000, 0)))
	if err != nil {
		panic(err)
	}
	if err := s.Close(); err != nil { // the last close checkpoints the WAL into the .db files
		panic(err)
	}
	os.Setenv(templateEnv, dir)
	defer os.Unsetenv(templateEnv)
	return run()
}

// seedFromTemplate copies the migrated files of WithTemplate into a directory
// with no database yet. A directory that already has one (a restart) and a
// process without WithTemplate are left alone.
func seedFromTemplate(dir string) error {
	tpl := os.Getenv(templateEnv)
	if _, err := os.Stat(filepath.Join(dir, "work.db")); err == nil || tpl == "" {
		return nil
	}
	ents, err := os.ReadDir(tpl)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".db") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(tpl, e.Name()))
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, e.Name()), b, 0o600)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
