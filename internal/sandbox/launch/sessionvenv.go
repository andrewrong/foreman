package launch

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// D-184: a session checkout outlives the run dir, and so does its uv-built
// .venv, whose files link into the private uv cache (archive-v0 farm) of the Run
// that built it. Before a Run links its own farm (archive-v0 linked,
// UV_LINK_MODE=symlink) every uv .venv of the checkout that links into a farm
// of another Run is removed, so that `uv sync` rebuilds it from the warm cache
// instead of reporting "Checked N packages" and leaving a venv that cannot
// import. Whether such a link still resolves is not asked: the policy of this
// Run does not necessarily allow reading the other Run's directory. Nothing here
// may fail a Run: whatever cannot be judged (a bound reached, a read error, a
// farm whose Run is still alive) or removed sends the Run back to a cloned
// archive-v0 (D-178 6).
const (
	venvScanDepth   = 3    // directories below the checkout root that may hold a uv project
	venvScanDirs    = 2000 // directories read when looking for uv projects
	venvScanEntries = 40000
	venvName        = ".venv"
	farmDir         = "/" + uvLinked + "/"
)

var errVenvBound = errors.New("scan bound reached")

// sessionVenvsReady drops the uv-built .venv directories of the checkout that
// link into the farm of another Run and reports whether a linked farm is safe:
// false when anything could not be judged or removed. An empty checkout (no
// session repo) has none.
func sessionVenvsReady(repo string) bool {
	if repo == "" {
		return true
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return true // no checkout to protect
	}
	defer root.Close()
	venvs, err := uvProjectVenvs(root)
	ready := err == nil
	if err != nil {
		slog.Warn("session checkout not fully scanned for .venv: uv cache is cloned", "err", err)
	}
	for _, rel := range venvs {
		owners, err := venvFarmOwners(root, repo, rel)
		if err != nil {
			slog.Warn("session .venv not judged: uv cache is cloned", "venv", rel, "err", err)
			ready = false
			continue
		}
		if len(owners) == 0 {
			continue
		}
		if dir, busy := liveOwner(owners); busy {
			slog.Warn("session .venv links into the farm of a Run still alive or unreadable: uv cache is cloned", "venv", rel, "run_dir", dir)
			ready = false
			continue
		}
		if err := root.RemoveAll(rel); err != nil {
			slog.Warn("session .venv not removed: uv cache is cloned", "venv", rel, "err", err)
			ready = false
		}
	}
	return ready
}

// liveOwner reports the first run directory in owners whose detached session is
// alive, or whose pid.json cannot be read (then it cannot be told).
func liveOwner(owners []string) (string, bool) {
	for _, dir := range owners {
		pf, ok, err := ReadPidFile(dir)
		if err != nil || (ok && pf.Alive()) {
			return dir, true
		}
	}
	return "", false
}

// uvProjectVenvs lists, relative to root, the .venv directories that sit beside
// a uv.lock or pyproject.toml, are real directories reached through real
// directories only, and hold a pyvenv.cfg. The scan is bounded in depth and
// size and never follows a link; a bound reached or a directory that cannot be
// read is an error (the result then is partial).
func uvProjectVenvs(root *os.Root) ([]string, error) {
	var out []string
	queue, seen := []string{"."}, 0
	for depth := 0; depth <= venvScanDepth && len(queue) > 0; depth++ {
		var next []string
		for _, dir := range queue {
			if seen++; seen > venvScanDirs {
				return out, errVenvBound
			}
			if venvBeside(root, dir) {
				out = append(out, path.Join(dir, venvName))
			}
			if depth == venvScanDepth {
				continue
			}
			ents, err := fs.ReadDir(root.FS(), dir)
			if err != nil {
				return out, err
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
	return out, nil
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

// venvFarmOwners returns the run directories whose uv farm the links in the
// site-packages of the .venv at rel point into: the directory holding the
// "<cache>/archive-v0" a link target names. A .venv without such a link (real
// files of the clone mode before D-184, links elsewhere) has none. Looking at
// the whole tree is bounded by venvScanEntries; a bound reached or an entry that
// cannot be read is an error.
func venvFarmOwners(root *os.Root, repo, rel string) ([]string, error) {
	venv, err := root.OpenRoot(rel)
	if err != nil {
		return nil, err
	}
	defer venv.Close()
	libs, err := fs.Glob(venv.FS(), "lib/python*/site-packages")
	if err != nil {
		return nil, err
	}
	entries, set := 0, map[string]bool{}
	for _, sp := range libs {
		err := fs.WalkDir(venv.FS(), sp, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entries++; entries > venvScanEntries {
				return errVenvBound
			}
			if d.Type()&fs.ModeSymlink == 0 {
				return nil
			}
			tgt, err := venv.Readlink(p)
			if err != nil {
				return err
			}
			if !filepath.IsAbs(tgt) {
				tgt = filepath.Join(repo, rel, path.Dir(p), tgt)
			}
			if i := strings.Index(tgt, farmDir); i >= 0 {
				set[filepath.Dir(tgt[:i])] = true // <run dir>/<cache name>/archive-v0/...
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	out := make([]string, 0, len(set))
	for d := range set {
		out = append(out, d)
	}
	return out, nil
}
