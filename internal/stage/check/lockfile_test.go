package check

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// lockfilePrepare prints a captured real bun output (spec/model testdata), exits 1.
func lockfilePrepare(t *testing.T) []string {
	t.Helper()
	p, _ := filepath.Abs(filepath.Join("..", "..", "spec", "model", "testdata", "lockfile", "bun-lockfile-frozen.txt"))
	return []string{"sh", "-c", `cat "$1"; exit 1`, "sh", p}
}

// test:check-lockfile-mismatch-is-a-requirement-failure (D-544): the coder's check
// fails as a requirement (regenerate and commit the lockfile), not as infra.
func TestCheckLockfileMismatchIsARequirementFailure(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, skippedRootSeed())
	ev, log := runProfiles(t, w, tsOnlyEslint(lockfilePrepare(t)), wideOverride([]string{"sh", "-c", "true"}))
	if ev.Name != model.EventCheckFail || len(ev.FailingTests) != 1 || ev.FailingTests[0] != "lockfile" {
		t.Fatalf("event %+v, want check_fail with failing test lockfile\n%s", ev, log)
	}
	mustHave(t, ev.LogTail, "does not match", "regenerate", "package manager version", "commit", "lockfile had changes")
}

// test:health-lockfile-mismatch-stays-environment (D-544): no coder on health/base runs.
func TestHealthLockfileMismatchStaysEnvironment(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, skippedRootSeed())
	req := w.healthReq(w.fetchHead())
	req.Profiles = tsOnlyEslint(lockfilePrepare(t))
	req.Override = wideOverride([]string{"sh", "-c", "true"}) // makes the skipped root prepare (D-350)
	h, err := RunHealth(context.Background(), w.env, req)
	if err != nil || h.OK || !h.Env {
		t.Fatalf("health %+v err %v, want an environment failure", h, err)
	}
	mustHave(t, h.Detail, "L0 prepare", "lockfile had changes")
}
