package app

import (
	"log/slog"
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
	dir := miseDir()
	if dir == "" {
		return path
	}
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

// miseDir is the directory of the mise binary on foremand's own PATH, or ""
// when there is none.
func miseDir() string {
	bin, err := exec.LookPath("mise")
	if err != nil {
		return ""
	}
	if bin, err = filepath.Abs(bin); err != nil {
		return ""
	}
	return filepath.Dir(bin)
}

// logMiseDir records at startup which mise directory the check PATH carries
// (D-380), or that there is none.
func logMiseDir(log *slog.Logger) {
	if d := miseDir(); d != "" {
		log.Info("mise found; its directory is on the check PATH and readable in the sandbox", "dir", d)
		return
	}
	log.Warn("mise not found on foremand's PATH; acceptance commands that start with mise cannot run")
}
