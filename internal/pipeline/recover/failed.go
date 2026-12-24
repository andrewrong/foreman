package recover

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/shorttmp"
)

// FailedRunsDir is FOREMAN_HOME/runs-failed (D-108): the evidence of Runs
// whose outcome was not ok, kept for FailedRunTTL.
func FailedRunsDir(home string) string { return filepath.Join(home, "runs-failed") }

// FailedRunTTL is how long a failed Run's evidence is kept (D-108).
const FailedRunTTL = 7 * 24 * time.Hour

// isEvidence reports whether a file name is one of the kinds of a run directory that are evidence:
// session stdout/stderr logs, result.json, context.md, prompt.md, L0 logs,
// srt-settings.json. Cache copies (gocache, gomodcache), home, the worktree
// and the L0 checkout are directories and are never copied.
func isEvidence(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".log", ".json", ".md":
		return true
	}
	return false
}

func validRunID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, `/\`) && !strings.ContainsRune(id, 0)
}

// KeepFailedRun copies the regular evidence files directly inside
// runs/<run id>/ to runs-failed/<run id>/ (replacing an earlier copy) and
// stamps the entry with now, the start of its retention. Symbolic links and
// directories are skipped. A missing run directory, or one without evidence,
// is not an error and creates nothing. The caller removes the run directory
// afterwards (RemoveRunDir).
func KeepFailedRun(home, runID string, now time.Time) error {
	if !validRunID(runID) {
		return fmt.Errorf("recover: invalid run id %q", runID)
	}
	src := filepath.Join(RunsDir(home), runID)
	entries, err := os.ReadDir(src)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var files []string
	for _, e := range entries {
		if e.Type().IsRegular() && isEvidence(e.Name()) {
			files = append(files, e.Name())
		}
	}
	if len(files) == 0 {
		return nil
	}
	root := FailedRunsDir(home)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(root, "."+runID+".tmp")
	if err := shorttmp.RemoveAll(tmp); err != nil {
		return err
	}
	if err := os.Mkdir(tmp, 0o700); err != nil {
		return err
	}
	for _, name := range files {
		if err := copyFile(filepath.Join(src, name), filepath.Join(tmp, name)); err != nil {
			_ = shorttmp.RemoveAll(tmp)
			return err
		}
	}
	if err := os.Chtimes(tmp, now, now); err != nil {
		_ = shorttmp.RemoveAll(tmp)
		return err
	}
	dst := filepath.Join(root, runID)
	if err := shorttmp.RemoveAll(dst); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// SweepFailedRuns removes the entries of runs-failed/ older than
// FailedRunTTL at now (startup and once a day, D-108). It returns how many
// it removed.
func SweepFailedRuns(home string, now time.Time) (int, error) {
	root := FailedRunsDir(home)
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, e := range entries {
		path := filepath.Join(root, e.Name())
		fi, err := os.Lstat(path)
		if err != nil || now.Sub(fi.ModTime()) <= FailedRunTTL {
			continue
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			err = os.Remove(path)
		} else {
			err = shorttmp.RemoveAll(path)
		}
		if err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}
