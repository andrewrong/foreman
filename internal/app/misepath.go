package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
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

// logMiseData records the mise data directory the sandbox reads (D-381), or
// that none is granted.
func logMiseData(log *slog.Logger, d policy.MiseDirs) {
	if d.Data == "" {
		log.Warn("mise data directory unknown; mise exec in the sandbox cannot see installed tools")
		return
	}
	log.Info("mise data directory is readable in the sandbox; mise runs offline there", "dir", d.Data)
}

// miseData asks the mise on foremand's PATH for its data directory (D-381):
// inside the sandbox HOME is a run directory, so mise reads that directory to
// find the tools the owner already installed. Zero without mise, when mise does
// not answer, or when the directory does not exist (a policy path must exist).
func miseData() policy.MiseDirs {
	bin, err := exec.LookPath("mise")
	if err != nil {
		return policy.MiseDirs{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second) // real-clock: bounds a child process
	defer cancel()
	dirs, err := miseDirsOf(ctx, bin)
	if err != nil {
		return policy.MiseDirs{}
	}
	if fi, err := os.Stat(dirs.Data); err != nil || !fi.IsDir() {
		return policy.MiseDirs{}
	}
	return dirs
}

// miseDirsOf asks the mise binary bin for its data directory (`mise doctor
// --json`), so nothing is hard-coded: MISE_DATA_DIR, XDG_DATA_HOME and the
// platform default are all honoured by mise itself (D-381).
func miseDirsOf(ctx context.Context, bin string) (policy.MiseDirs, error) {
	out, err := exec.CommandContext(ctx, bin, "doctor", "--json").Output()
	if err != nil && len(out) == 0 {
		return policy.MiseDirs{}, fmt.Errorf("app: mise doctor --json: %w", err)
	}
	var doc struct {
		Dirs struct {
			Data string `json:"data"`
		} `json:"dirs"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return policy.MiseDirs{}, fmt.Errorf("app: parse mise doctor: %w", err)
	}
	if !filepath.IsAbs(doc.Dirs.Data) {
		return policy.MiseDirs{}, fmt.Errorf("app: mise doctor: data dir %q is not absolute", doc.Dirs.Data)
	}
	return policy.MiseDirs{Data: filepath.Clean(doc.Dirs.Data)}, nil
}
