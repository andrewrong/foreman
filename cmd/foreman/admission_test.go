package main

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:admission-unsupported-pm-in-health-and-config-check (D-323 5): a
// project whose default branch uses bun (an unsupported package manager) and
// whose last health check failed with a sandbox-write error is shown by
// `foreman config check` with the S1 file, read from the real mirror without
// running L0; S2 is gone, so the health record adds no item (D-681). A project
// with no mirror shows S1 as unknown. The command still
// exits 0: the standard is surfaced here, not enforced.
func TestAdmissionUnsupportedPmInHealthAndConfigCheck(t *testing.T) {
	ctx := context.Background()
	home := keeperHome(t, "")
	t.Setenv("FOREMAN_HOME", home)

	var out, errb bytes.Buffer
	if code := run([]string{"config", "check"}, &out, &errb); code != 0 {
		t.Fatalf("config check: exit %d: %s", code, errb.String())
	}
	if s := out.String(); !strings.Contains(s, "foreman") || !strings.Contains(s, "S1 unknown") || strings.Contains(s, "S2") {
		t.Errorf("without mirror and record S1 must be unknown and S2 absent:\n%s", s)
	}

	mirror := filepath.Join(home, "projects", "foreman", "repo.git")
	work := t.TempDir()
	testkit.Mkdir(t, filepath.Dir(mirror))
	testkit.Git(t, work, "init", "-q", "-b", "dev/v1")
	for name, body := range map[string]string{"package.json": "{}", "a.ts": "", "tsconfig.json": "{}", "bun.lockb": "", "mise.toml": "[tools]\nnode = \"22\"\n"} {
		testkit.WriteFile(t, filepath.Join(work, name), body)
	}
	testkit.Git(t, work, "add", "-A")
	testkit.Git(t, work, "commit", "-q", "-m", "seed")
	testkit.Git(t, work, "clone", "-q", "--bare", work, mirror)

	stores, err := sqlite.Open(ctx, filepath.Join(home, "db"), clock.NewFake(time.Unix(1_800_000_000, 0)))
	if err != nil {
		t.Fatal(err)
	}
	rec := `{"head":"x","at":"2027-01-01T00:00:00Z","config":"c","ok":false,"log_tail":"--- FAIL: TestLock (0.01s)\n    pg_test.go:21: open /tmp/x.lock: operation not permitted\nFAIL\nFAIL\texample.test/pg\t0.02s\n"}`
	if err := stores.Global.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES ('health/foreman', ?)`, rec)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	stores.Close()

	out.Reset()
	errb.Reset()
	if code := run([]string{"config", "check"}, &out, &errb); code != 0 {
		t.Fatalf("config check: exit %d: %s", code, errb.String())
	}
	s := out.String()
	for _, want := range []string{"config ok", "S1", "bun.lockb"} {
		if !strings.Contains(s, want) {
			t.Errorf("config check output lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "S2") {
		t.Errorf("S2 is removed (D-681):\n%s", s)
	}
}
