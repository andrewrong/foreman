package check

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// lockfilePrepare prints a captured real install output (testdata/lockfile), exits 1.
func lockfilePrepare(t *testing.T, sample string) []string {
	t.Helper()
	p, _ := filepath.Abs(filepath.Join("testdata", "lockfile", sample))
	return []string{"sh", "-c", `cat "$1"; exit 1`, "sh", p}
}

// test:check-lockfile-mismatch-is-a-requirement-failure (D-544): a lockfile/manifest
// mismatch from pnpm, bun, npm or yarn classic fails as a requirement (regenerate
// and commit it); a missing cache entry or an unfetchable declared pm stays infra.
func TestCheckLockfileMismatchIsARequirementFailure(t *testing.T) {
	t.Parallel()
	for sample, line := range map[string]string{
		"pnpm12-frozen-with-outdated-lockfile.txt":  "ERR_PNPM_FROZEN_LOCKFILE_WITH_OUTDATED_LOCKFILE",
		"pnpm12-outdated-lockfile.txt":              "ERR_PNPM_OUTDATED_LOCKFILE",
		"pnpm10-outdated-lockfile.txt":              "ERR_PNPM_OUTDATED_LOCKFILE",
		"bun-lockfile-frozen.txt":                   "error: lockfile had changes, but lockfile is frozen",
		"npm-ci-out-of-sync.txt":                    "npm ci` can only install packages when your package.json and package-lock.json",
		"yarn1-frozen-lockfile.txt":                 "error Your lockfile needs to be updated, but yarn was run with `--frozen-lockfile`.",
		"neg-bun-not-in-cache.txt":                  "", // infra: no lockfile mismatch
		"neg-pnpm10-cannot-fetch-declared-pnpm.txt": "",
	} {
		t.Run(sample, func(t *testing.T) {
			t.Parallel()
			w := newWorldSeeded(t, nil, skippedRootSeed())
			ev, log := runProfiles(t, w, tsOnlyEslint(lockfilePrepare(t, sample)), wideOverride([]string{"sh", "-c", "true"}))
			if want := map[bool]string{true: model.EventCheckFail, false: model.EventInfra}[line != ""]; ev.Name != want {
				t.Fatalf("event %+v, want %s\n%s", ev, want, log)
			} else if line != "" {
				mustHave(t, ev.LogTail, "does not match", "regenerate", "package manager version", "commit", line)
			}
		})
	}
}

// test:health-lockfile-mismatch-stays-environment (D-544): no coder on health/base runs.
func TestHealthLockfileMismatchStaysEnvironment(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, skippedRootSeed())
	req := w.healthReq(w.fetchHead())
	req.Profiles = tsOnlyEslint(lockfilePrepare(t, "bun-lockfile-frozen.txt"))
	req.Override = wideOverride([]string{"sh", "-c", "true"}) // makes the skipped root prepare (D-350)
	h, err := RunHealth(context.Background(), w.env, req)
	if err != nil || h.OK || !h.Env {
		t.Fatalf("health %+v err %v, want an environment failure", h, err)
	}
	mustHave(t, h.Detail, "L0 prepare", "lockfile had changes")
}
