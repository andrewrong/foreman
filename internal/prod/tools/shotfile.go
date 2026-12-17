package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// ShotOutPath says where the PNG goes: out, which must be inside the caller's
// TMPDIR (a regular file or nothing yet, never a link), or a new file there
// when out is empty (D-503). It returns the absolute path.
func ShotOutPath(out, project, service string) (string, error) {
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return "", err
	}
	if out == "" {
		name := "foreman-shot-" + unsafeName.ReplaceAllString(project+"-"+service, "_") + "-*.png"
		f, err := os.CreateTemp(tmp, name)
		if err != nil {
			return "", err
		}
		defer f.Close()
		return f.Name(), nil
	}
	abs, err := filepath.Abs(out)
	if err != nil {
		return "", err
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(tmp, dir); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("--out must be inside your TMPDIR (%s)", tmp)
	}
	abs = filepath.Join(dir, filepath.Base(abs))
	switch fi, err := os.Lstat(abs); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return "", err
	case !fi.Mode().IsRegular():
		return "", fmt.Errorf("--out %s is not a regular file (a directory or symlink is refused)", out)
	}
	return abs, nil
}

// WriteShot writes the PNG of reply to abs (mode 0600) and returns what the
// command prints: the status line, the file, and what the page logged.
func WriteShot(abs, reply string) (string, error) {
	rep, err := ParseShotReply(reply)
	if err != nil {
		return "", err
	}
	if err := writeAtomic(abs, rep.PNG); err != nil {
		return "", err
	}
	status, rest, _ := strings.Cut(rep.Text, "\n")
	out := status + "\nfile: " + abs
	if rest != "" {
		out += "\n" + rest
	}
	return out, nil
}
