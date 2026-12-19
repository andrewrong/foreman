package model

import (
	"os"
	"path/filepath"
	"testing"
)

// test:lockfile-mismatch-names-the-package-manager (D-544): real captured install
// output (testdata/lockfile) of a frozen install whose lockfile is out of date
// names the manager; a missing cache entry or an unfetchable declared pm does not.
func TestLockfileMismatchNamesThePackageManager(t *testing.T) {
	t.Parallel()
	for sample, want := range map[string]string{
		"pnpm12-frozen-with-outdated-lockfile.txt":  "pnpm",
		"pnpm12-outdated-lockfile.txt":              "pnpm",
		"pnpm10-outdated-lockfile.txt":              "pnpm",
		"bun-lockfile-frozen.txt":                   "bun",
		"npm-ci-out-of-sync.txt":                    "npm",
		"yarn1-frozen-lockfile.txt":                 "yarn",
		"neg-bun-not-in-cache.txt":                  "",
		"neg-pnpm10-cannot-fetch-declared-pnpm.txt": "",
	} {
		b, err := os.ReadFile(filepath.Join("testdata", "lockfile", sample))
		if err != nil {
			t.Fatal(err)
		}
		if got := LockfileMismatch(string(b)); got != want {
			t.Errorf("%s: manager %q, want %q", sample, got, want)
		}
	}
}
