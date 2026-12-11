package app

import (
	"os/exec"
	"path/filepath"
)

// withMiseDir appends the directory of the mise binary on foremand's own PATH
// to the PATH given to check and L0 runs (D-379). The toolchain (D-085) adds
// the installed tools' directories, never mise itself, so an acceptance command
// like `mise exec -- npx ...` could not start in the sandbox and the program
// probe (D-309) rejected it. The directory goes last: the system tools keep
// their place. Without mise on foremand's PATH, or with its directory already
// on path, path is returned unchanged.
func withMiseDir(path string) string {
	bin, err := exec.LookPath("mise")
	if err != nil {
		return path
	}
	if bin, err = filepath.Abs(bin); err != nil {
		return path
	}
	dir := filepath.Dir(bin)
	for _, d := range filepath.SplitList(path) {
		if d == dir {
			return path
		}
	}
	if path == "" {
		return dir
	}
	return path + ":" + dir
}
