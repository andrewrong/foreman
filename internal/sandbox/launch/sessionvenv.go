package launch

import (
	"context"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// D-184: a session checkout outlives the run dir, and so does its uv-built
// .venv, whose files link into the private uv cache of the Run that built it.
// Before a Run links its own farm (archive-v0 linked, UV_LINK_MODE=symlink) the
// links of such a .venv that no longer resolve are removed with the .venv, so
// that `uv sync` rebuilds it from the warm cache instead of reporting
// "Checked N packages" and leaving a venv that cannot import. Nothing here may
// fail a Run: when a stale .venv cannot be removed the Run clones archive-v0 as
// before (D-178 ⑥).
const (
	venvScanDepth   = 3   // directories below the checkout root that may hold a uv project
	venvScanDirs    = 400 // directories read when looking for uv projects
	venvScanEntries = 4000
	venvScanLinks   = 200
	venvGitTimeout  = 10 * time.Second
	venvName        = ".venv"
)

// sessionVenvsReady drops the stale uv-built .venv directories of the checkout
// and reports whether a linked farm is safe: false when one could not be
// judged or removed. An empty checkout (no session repo) has none.
func sessionVenvsReady(repo string) bool {
	if repo == "" {
		return true
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return true // no checkout to protect
	}
	defer root.Close()
	ready := true
	for _, rel := range uvProjectVenvs(root) {
		stale, err := venvStale(root, repo, rel)
		if err != nil || !stale {
			if err != nil {
				slog.Warn("session .venv not checked: uv cache is cloned", "venv", rel, "err", err)
				ready = false
			}
			continue
		}
		if tracked, err := gitTracked(repo, rel); err != nil || tracked {
			slog.Warn("session .venv is tracked or git is unusable: uv cache is cloned", "venv", rel, "err", err)
			ready = false
			continue
		}
		if err := root.RemoveAll(rel); err != nil {
			slog.Warn("stale session .venv not removed: uv cache is cloned", "venv", rel, "err", err)
			ready = false
		}
	}
	return ready
}

// uvProjectVenvs lists, relative to root, the .venv directories that sit beside
// a uv.lock or pyproject.toml, are real directories reached through real
// directories only, and hold a pyvenv.cfg. The scan is bounded in depth and
// size and never follows a link.
func uvProjectVenvs(root *os.Root) []string {
	var out []string
	queue, seen := []string{"."}, 0
	for depth := 0; depth <= venvScanDepth && len(queue) > 0; depth++ {
		var next []string
		for _, dir := range queue {
			if seen++; seen > venvScanDirs {
				return out
			}
			if venvBeside(root, dir) {
				out = append(out, path.Join(dir, venvName))
			}
			if depth == venvScanDepth {
				continue
			}
			ents, err := fs.ReadDir(root.FS(), dir)
			if err != nil {
				continue
			}
			for _, e := range ents {
				switch n := e.Name(); {
				case !e.IsDir() || n == ".git" || n == venvName || n == "node_modules" || n == "__pycache__":
				default:
					next = append(next, path.Join(dir, n)) // IsDir is false for a link
				}
			}
		}
		queue = next
	}
	return out
}

// venvBeside reports whether dir holds a uv project and a real .venv.
func venvBeside(root *os.Root, dir string) bool {
	isProject := false
	for _, f := range []string{"uv.lock", "pyproject.toml"} {
		if fi, err := root.Lstat(path.Join(dir, f)); err == nil && fi.Mode().IsRegular() {
			isProject = true
		}
	}
	if !isProject {
		return false
	}
	fi, err := root.Lstat(path.Join(dir, venvName))
	if err != nil || !fi.IsDir() {
		return false
	}
	cfg, err := root.Lstat(path.Join(dir, venvName, "pyvenv.cfg"))
	return err == nil && cfg.Mode().IsRegular()
}

// venvStale reports whether a link in the site-packages of the .venv at rel no
// longer resolves, the mark of a venv built against a cache that is gone. A
// venv of real files (the clone mode of before D-184) and one linking into a
// farm that still exists (a reused run dir, the Run's own cache) are not stale.
// Only the first venvScanLinks links of the first venvScanEntries entries are
// looked at: every link of one venv points into the same farm.
func venvStale(root *os.Root, repo, rel string) (bool, error) {
	venv, err := root.OpenRoot(rel)
	if err != nil {
		return false, err
	}
	defer venv.Close()
	libs, err := fs.Glob(venv.FS(), "lib/python*/site-packages")
	if err != nil {
		return false, err
	}
	entries, links, stale := 0, 0, false
	for _, sp := range libs {
		_ = fs.WalkDir(venv.FS(), sp, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if entries++; entries > venvScanEntries || links >= venvScanLinks || stale {
				return fs.SkipAll
			}
			if d.Type()&fs.ModeSymlink == 0 {
				return nil
			}
			links++
			tgt, err := venv.Readlink(p)
			if err != nil {
				return nil
			}
			if !filepath.IsAbs(tgt) {
				tgt = filepath.Join(repo, rel, path.Dir(p), tgt)
			}
			if _, err := os.Stat(tgt); err != nil && os.IsNotExist(err) {
				stale = true
			}
			return nil
		})
	}
	return stale, nil
}

// gitTracked reports whether the index of the checkout lists anything at rel.
// git runs outside the sandbox on a checkout the session controls, so the
// config keys that make it run programs are overridden and the global and
// system config are not read.
func gitTracked(repo, rel string) (bool, error) {
	git, err := exec.LookPath("git")
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), venvGitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, git, "-C", repo, "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null",
		"ls-files", "-z", "--cached", "--", ":(literal)"+rel)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) != "", nil
}
