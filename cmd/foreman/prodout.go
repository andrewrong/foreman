package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/prod/tools"
)

// checkOutPath makes sure --out names a regular file or nothing yet: a
// directory or a symlink is refused (D-448). It returns the absolute path;
// where the file may live is left to the OS sandbox.
func checkOutPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	fi, err := os.Lstat(abs)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return abs, nil
	case err != nil:
		return "", err
	case !fi.Mode().IsRegular():
		return "", fmt.Errorf("--out %s is not a regular file (a directory or symlink is refused)", path)
	}
	return abs, nil
}

// writeOut writes the reply body to abs (mode 0600, replacing a regular file
// atomically, never following a link) and returns the summary printed instead
// of the body (D-448).
func writeOut(abs, reply string) (string, error) {
	rep, err := tools.ParseFileReply(reply)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(abs), ".foreman-out-*")
	if err != nil {
		return "", err
	}
	_, werr := tmp.Write(rep.Body)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), abs)
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
		return "", werr
	}
	cut := "no"
	if rep.Truncated {
		cut = "yes (the body is longer than the 16 MiB cap)"
	}
	return fmt.Sprintf("HTTP %d\ncontent-type: %s\nbytes: %d\ntruncated: %s\nfile: %s", rep.Status, rep.ContentType, len(rep.Body), cut, abs), nil
}
