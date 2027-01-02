package shorttmp

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"golang.org/x/sys/unix"
)

// What a short disk may take out of an entry that stays (D-736): directories a
// package manager fills again, known by what is in them and not by name alone,
// and pnpm's store at the root of the volume.

var (
	reUVBucket = regexp.MustCompile(`^(archive|interpreter|sdists|simple|wheels)-v[0-9]+$`)
	reStoreVer = regexp.MustCompile(`^v[0-9]+$`)
)

const pnpmStoreName = ".pnpm-store"

func regular(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode().IsRegular()
}

// dependencyDir reports whether the real directory p can be built again: a
// node_modules beside its package.json, a Python .venv, or a uv cache (whose
// own checkouts are part of it).
func dependencyDir(p string) (is, uv bool) {
	switch filepath.Base(p) {
	case "node_modules":
		return regular(filepath.Join(filepath.Dir(p), "package.json")), false
	case ".venv":
		return regular(filepath.Join(p, "pyvenv.cfg")), false
	}
	if !regular(filepath.Join(p, "CACHEDIR.TAG")) {
		return false, false
	}
	ents, _ := os.ReadDir(p)
	uv = slices.ContainsFunc(ents, func(e fs.DirEntry) bool { return e.IsDir() && reUVBucket.MatchString(e.Name()) })
	return uv, uv
}

// dependencies lists the dependency directories inside the entry at p of the
// window directory dir that nothing has used for pressureIdle, that nothing
// holds and that git does not track.
func (w WindowTmp) dependencies(dir, p string, dev uint64, held func() map[uint64]bool, tracked *gitIndex) (out []WindowItem) {
	_ = filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		is, uv := dependencyDir(q)
		if !is {
			return nil
		}
		s := w.scan(q, dev)
		idle := w.Now.Sub(s.newest)
		if idle >= pressureIdle && !s.unsure && (uv || !s.git) && unheld(s, held) && !tracked.under(dir, q) {
			name, _ := filepath.Rel(dir, q)
			out = append(out, WindowItem{Name: name, Bytes: s.bytes, Idle: idle, Cache: true, Short: true, ownGit: uv})
		}
		return fs.SkipDir
	})
	return out
}

// gitIndex reads which paths repositories track, each index once a pass.
type gitIndex struct{ files map[string][]string }

// under reports that something at or inside p may be tracked by a repository
// between p and top: yes whenever that cannot be told.
func (g *gitIndex) under(top, p string) bool {
	for repo := filepath.Dir(p); repo != top && len(repo) > len(top); repo = filepath.Dir(repo) {
		index, is, ok := indexOf(repo)
		if !ok {
			return true
		}
		if !is {
			continue
		}
		rel, err := filepath.Rel(repo, p)
		// git and the disk may spell a non-ASCII name differently.
		if err != nil || strings.ContainsFunc(rel, func(r rune) bool { return r > unicode.MaxASCII }) {
			return true
		}
		files, seen := g.files[index]
		if !seen {
			if files, err = lsFiles(index); err != nil {
				return true
			}
			g.files[index] = files
		}
		rel = strings.ToLower(filepath.ToSlash(rel))
		if slices.ContainsFunc(files, func(f string) bool {
			f = strings.ToLower(f)
			// A sparse index names a directory it does not list, with a slash.
			return f == rel || strings.HasPrefix(f, rel+"/") || strings.HasSuffix(f, "/") && strings.HasPrefix(rel+"/", f)
		}) {
			return true
		}
	}
	return false
}

// indexOf finds the index of the repository whose work tree is dir. is is false
// where there is none (an empty .git file is a marker, not a repository); ok is
// false when there is one whose index cannot be found.
func indexOf(dir string) (index string, is, ok bool) {
	dot := filepath.Join(dir, ".git")
	fi, err := os.Lstat(dot)
	switch {
	case os.IsNotExist(err):
		return "", false, true
	case err != nil:
		return "", false, false
	case fi.Mode().IsRegular() && fi.Size() == 0:
		return "", false, true
	case fi.Mode().IsRegular() && fi.Size() < 4096: // a linked work tree
		data, err := os.ReadFile(dot)
		gitDir, found := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
		if err != nil || !found {
			return "", false, false
		}
		if !filepath.IsAbs(gitDir) {
			gitDir = filepath.Join(dir, gitDir)
		}
		dot = gitDir
	case !fi.IsDir():
		return "", false, false
	}
	index = filepath.Join(dot, "index")
	return index, true, regular(index)
}

// lsFiles lists the paths of an index. git runs in an empty repository of ours
// that is only pointed at the file: nothing the window's repository configures
// is read, so nothing of it runs.
func lsFiles(index string) ([]string, error) {
	own, err := os.MkdirTemp("", "foreman-lsfiles-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(own)
	for _, d := range []string{"objects", "refs"} {
		if err := os.Mkdir(filepath.Join(own, d), 0o700); err != nil {
			return nil, err
		}
	}
	if err := os.WriteFile(filepath.Join(own, "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute) // real-clock: bounds an external program
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "--git-dir="+own, "--work-tree="+own, "-c", "core.fsmonitor=", "ls-files", "-z", "--cached")
	cmd.Dir = own
	cmd.Env = []string{"PATH=" + os.Getenv("PATH") + ":/usr/bin", "HOME=" + own, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_INDEX_FILE=" + index, "GIT_OPTIONAL_LOCKS=0"}
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range bytes.Split(out, []byte{0}) {
		if len(f) > 0 {
			files = append(files, string(f))
		}
	}
	return files, nil
}

// pnpmStore judges the store pnpm makes at the root of a volume: as a whole,
// after windowKeep, or pressureIdle when space is short. ok is false without one.
func (w WindowTmp) pnpmStore(dev uint64, held func() map[uint64]bool) (use WindowUse, ok bool) {
	p := filepath.Join(w.Root, pnpmStoreName)
	var st unix.Stat_t
	if !w.OnVolume || unix.Lstat(p, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || uint64(st.Dev) != dev || int(st.Uid) != os.Getuid() {
		return use, false
	}
	vers, _ := os.ReadDir(p)
	if !slices.ContainsFunc(vers, func(e fs.DirEntry) bool {
		fi, err := os.Lstat(filepath.Join(p, e.Name(), "files"))
		return e.IsDir() && reStoreVer.MatchString(e.Name()) && err == nil && fi.IsDir()
	}) {
		return use, false
	}
	s := w.scan(p, dev)
	use = WindowUse{ID: volumeRoot, Bytes: s.bytes}
	idle := w.Now.Sub(s.newest)
	if idle >= pressureIdle && !s.unsure && !s.git && unheld(s, held) {
		use.Items = []WindowItem{{Name: pnpmStoreName, Bytes: s.bytes, Idle: idle, Cache: true, Short: idle < windowKeep}}
	}
	return use, true
}
