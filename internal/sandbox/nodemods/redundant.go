package nodemods

import (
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
