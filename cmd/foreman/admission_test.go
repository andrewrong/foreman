package main

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

func admGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@users.noreply.example", "-c", "commit.gpgsign=false"}, args...)...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// test:admission-unsupported-pm-in-health-and-config-check (D-323 5): a
// project whose default branch uses bun (an unsupported package manager) and
// whose last health check failed with a sandbox-write error is shown by
// `foreman config check` with the S1 file and the S2 class, test and hint,
// read from the real mirror and global.db without running L0; a project with
// no mirror and no health record shows both as unknown. The command still
// exits 0: the standard is surfaced here, not enforced.
func TestAdmissionUnsupportedPmInHealthAndConfigCheck(t *testing.T) {
	ctx := context.Background()
	home := keeperHome(t, "")
	t.Setenv("FOREMAN_HOME", home)

	var out, errb bytes.Buffer
	if code := run([]string{"config", "check"}, &out, &errb); code != 0 {
		t.Fatalf("config check: exit %d: %s", code, errb.String())
	}
	if s := out.String(); !strings.Contains(s, "foreman") || strings.Count(s, "unknown") < 2 {
		t.Errorf("without mirror and record both items must be unknown:\n%s", s)
	}

	mirror := filepath.Join(home, "projects", "foreman", "repo.git")
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(mirror), 0o700); err != nil {
		t.Fatal(err)
	}
	admGit(t, work, "init", "-q", "-b", "dev/v1")
	for name, body := range map[string]string{"package.json": "{}", "a.ts": "", "tsconfig.json": "{}", "bun.lockb": "", "mise.toml": "[tools]\nnode = \"22\"\n"} {
		if err := os.WriteFile(filepath.Join(work, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	admGit(t, work, "add", "-A")
	admGit(t, work, "commit", "-q", "-m", "seed")
	admGit(t, work, "clone", "-q", "--bare", work, mirror)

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
	for _, want := range []string{"config ok", "S1", "bun.lockb", "S2", "H1", "TestLock", "example.test/pg", "TMPDIR"} {
		if !strings.Contains(s, want) {
			t.Errorf("config check output lacks %q:\n%s", want, s)
		}
	}
}
