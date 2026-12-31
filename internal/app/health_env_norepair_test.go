package app

import (
	"context"
	"encoding/base64"
	"path/filepath"
	"slices"
	"testing"

	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/testkit"
)

// pgEnvLog is the real failure of 2026-12-05: an embedded Postgres whose
// binaries cannot be downloaded in the sandbox.
const pgEnvLog = "--- FAIL: TestOpenStore (0.01s)\n" +
	"    pg_test.go:21: start embedded postgres: initdb template: unable to connect to https://repo1.maven.org/maven2\n" +
	"FAIL\nFAIL\texample.test/db\t0.02s\n"

// mixedLog adds a package with a real assertion failure.
const mixedLog = pgEnvLog +
	"--- FAIL: TestSum (0.00s)\n    sum_test.go:9: Sum(1, 2) != 3\n" +
	"FAIL\nFAIL\texample.test/sum\t0.03s\n"

func healthWithLog(t *testing.T, log string) (failure.HealthRecord, []failure.IssueEntry) {
	t.Helper()
	// base64 keeps the log out of the command line, which the stage echoes into its own log.
	enc := base64.StdEncoding.EncodeToString([]byte(log))
	p, head := composeHealth(t, schema.CICheck{Name: "pg", L0: []string{"sh", "-c", "echo " + enc + " | base64 -d; exit 1"}})
	home := t.TempDir()
	testkit.WriteFile(t, filepath.Join(home, "db", ".keep"), "") // the issue log lives under db/
	issues := failure.NewIssueLog(home, p.health.Clock)
	p.health.Issues = issues
	rec, err := p.health.Check(context.Background(), head)
	if err != nil {
		t.Fatal(err)
	}
	return rec, issues.Entries()
}

// test:health-env-no-repair (D-320): a health failure whose failing packages
// all fail on an unreachable network is recorded as environment-class (Env,
// an issue, the code gate closed) and names no failing test; a log with a real
// failure in another package is a plain failure that names that one only.
func TestHealthEnvNoRepair(t *testing.T) {
	t.Parallel()
	rec, issues := healthWithLog(t, pgEnvLog)
	if rec.OK || !rec.Env || len(rec.Failing) != 0 {
		t.Fatalf("record %+v, want an environment-class failure with no failing test", rec)
	}
	if len(issues) != 1 || issues[0].Class != failure.ClassEnv || issues[0].Reason != "unable to connect to" {
		t.Errorf("issues %+v, want one environment issue naming the signature", issues)
	}

	rec, issues = healthWithLog(t, mixedLog)
	if rec.OK || rec.Env {
		t.Fatalf("record %+v, want a plain failure for the mixed log", rec)
	}
	if len(rec.Failing) != 1 || rec.Failing[0].Pkg != "example.test/sum" || !slices.Equal(rec.Failing[0].Tests, []string{"TestSum"}) {
		t.Errorf("failing %+v, want exactly TestSum of example.test/sum", rec.Failing)
	}
	if len(issues) != 0 {
		t.Errorf("issues %+v, want none for a code failure", issues)
	}
}

// test:health-env-build-fail-not-env (D-320 4): a package that fails to build
// next to a network-class package makes the verdict a plain failure, with no
// environment issue and the gate open.
func TestHealthEnvBuildFailNotEnv(t *testing.T) {
	t.Parallel()
	rec, issues := healthWithLog(t, pgEnvLog+"FAIL\texample.test/broken [build failed]\n")
	if rec.OK || rec.Env || rec.EnvSig != "" {
		t.Fatalf("record %+v, want a plain failure when a package does not build", rec)
	}
	if len(issues) != 0 {
		t.Errorf("issues %+v, want none: the build failure is the project's own", issues)
	}
}
