package nodemods

import (
	"os"
	"path"
	"path/filepath"
	"strings"
)

// VersionEnv names the leased warm version to the processes of a Run.
const VersionEnv = "FOREMAN_WARM_VERSION"

// Redundant reports whether the command argv in dir is an install a linked tree
// (linked is the result of Sync) makes redundant: a pnpm install (install or i,
// flags aside) and nothing else, so another prepare command in the same root
// still runs.
func Redundant(dir string, argv []string, linked map[string]bool) bool {
	if len(argv) < 2 || filepath.Base(argv[0]) != "pnpm" || !linked[path.Clean(filepath.ToSlash(dir))] {
		return false
	}
	for _, a := range argv[1:] {
		if strings.HasPrefix(a, "-") {
			continue
		}
		return a == "install" || a == "i"
	}
	return false
}

// InstallLinked is the check stage's skip of a prepare install for a process
// inside the sandbox (the session's L0 script, D-673): the same link-or-drop
// against the files checkout has now, then the same judgment. Without a
// VersionEnv (no warm version) nothing is skipped.
func InstallLinked(checkout, dir string, argv []string) bool {
	ver := os.Getenv(VersionEnv)
	return ver != "" && Redundant(dir, argv, Sync(ver, checkout))
}
