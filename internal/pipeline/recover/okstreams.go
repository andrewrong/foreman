package recover

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/shorttmp"
)

// OKStreamsDir is FOREMAN_HOME/runs-ok (D-141 5): the stdout.log of the most
// recent Runs that ended well, kept to calibrate the silence thresholds. It
// lies beside runs/, so the D-086 invariant on runs/ is untouched.
func OKStreamsDir(home string) string { return filepath.Join(home, "runs-ok") }

// KeepOKStream copies runs/<run id>/stdout.log to runs-ok/<run id>/stdout.log,
// stamps the entry with now and removes all but the newest keep entries. A
// Run without a stdout.log (an L0 run) keeps nothing. keep <= 0 keeps nothing
// at all. The caller removes the run directory afterwards (RemoveRunDir).
func KeepOKStream(home, runID string, now time.Time, keep int) error {
	if keep <= 0 {
		return nil
	}
	if !validRunID(runID) {
		return fmt.Errorf("recover: invalid run id %q", runID)
	}
	src := filepath.Join(RunsDir(home), runID, "stdout.log")
	if fi, err := os.Lstat(src); err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	root := OKStreamsDir(home)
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
	if err := copyFile(src, filepath.Join(tmp, "stdout.log")); err != nil {
		_ = shorttmp.RemoveAll(tmp)
		return err
	}
	// D-162: the exact text the session was given, so what a review cost can be
	// read against what it was shown.
	if ctxMd := filepath.Join(RunsDir(home), runID, "context.md"); regular(ctxMd) {
		if err := copyFile(ctxMd, filepath.Join(tmp, "context.md")); err != nil {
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
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	return pruneOKStreams(root, keep)
}

func regular(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode().IsRegular()
}

// pruneOKStreams removes the oldest entries of root beyond keep. Age is the
// stamp KeepOKStream set; equal stamps are ordered by run id, which is
// r<base36 sequence>, so a longer id is newer.
func pruneOKStreams(root string, keep int) error {
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	type kept struct {
		name string
		at   time.Time
	}
	var all []kept
	for _, e := range entries {
		if !e.IsDir() || e.Name()[0] == '.' {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		all = append(all, kept{e.Name(), fi.ModTime()})
	}
	slices.SortFunc(all, func(a, b kept) int { // newest first
		switch {
		case a.at.After(b.at):
			return -1
		case a.at.Before(b.at):
			return 1
		case len(a.name) != len(b.name):
			return len(b.name) - len(a.name)
		}
		return -strings.Compare(a.name, b.name)
	})
	for i := keep; i < len(all); i++ {
		if err := shorttmp.RemoveAll(filepath.Join(root, all[i].name)); err != nil {
			return err
		}
	}
	return nil
}
