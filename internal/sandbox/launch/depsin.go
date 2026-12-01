package launch

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// D-178: a cache is read in place only while the checkout still has the
// dependency inputs the warm-up built it from. The warm-up records, per shared
// cache, the files that decide its content and their hash (depInputsName); a
// Run compares that with its own checkout and, when they differ or cannot be
// read, uses a private writable clone of that cache, as before D-178 (a session
// that adds a module or a package needs a writable cache).
const (
	depInputsName = "dep-inputs"
	// depFileMax bounds one input file read from a checkout (a session plants it).
	depFileMax = 16 << 20
)

type depRecord struct {
	Files []string `json:"files"`
	Hash  string   `json:"hash"`
}

// rootInputNames are the toolchain and package-manager files at the repository
// root that change what any language cache holds.
func rootInputNames() []string {
	return []string{"mise.toml", ".tool-versions", ".python-version", ".node-version", "pnpm-workspace.yaml", ".npmrc"}
}

// langInputFiles are the repository-relative input files of a language root.
func langInputFiles(l LangWarm) []string {
	var out []string
	for _, n := range langInputNames() {
		out = append(out, path.Join(l.Dir, n))
	}
	out = append(out, rootInputNames()...)
	slices.Sort(out)
	return slices.Compact(out)
}

// readInput reads the file rel of repo without following any link, at most
// depFileMax bytes. present is false when it does not exist; err when it
// exists but is a link, not a regular file, too big or unreadable.
func readInput(repo, rel string) (data []byte, present bool, err error) {
	cur := repo
	parts := strings.Split(filepath.ToSlash(path.Clean(rel)), "/")
	for i, p := range parts {
		cur = filepath.Join(cur, p)
		fi, e := os.Lstat(cur)
		if os.IsNotExist(e) {
			return nil, false, nil
		}
		if e != nil {
			return nil, true, e
		}
		if fi.Mode()&os.ModeSymlink != 0 || (i < len(parts)-1) != fi.IsDir() || (i == len(parts)-1 && !fi.Mode().IsRegular()) {
			return nil, true, syscall.EINVAL
		}
	}
	f, err := os.OpenFile(cur, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, true, err
	}
	defer f.Close()
	data, err = io.ReadAll(io.LimitReader(f, depFileMax+1))
	if err == nil && len(data) > depFileMax {
		err = syscall.EFBIG
	}
	return data, true, err
}

// hashInputs hashes files (repo-relative); an absent file counts as absent.
// ok is false when one cannot be read safely; found says whether any exists.
func hashInputs(repo string, files []string) (sum string, found, ok bool) {
	h := sha256.New()
	for _, f := range files {
		b, present, err := readInput(repo, f)
		if err != nil {
			return "", false, false
		}
		found = found || present
		c := sha256.Sum256(b)
		h.Write([]byte(f + "\x00"))
		if present {
			h.Write(c[:])
		}
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), found, true
}

// dependencyInputs lists, per shared cache, the input files of src.
func dependencyInputs(src string, langs []LangWarm) map[string][]string {
	m := map[string][]string{}
	if _, err := os.Stat(filepath.Join(src, "go.mod")); err == nil {
		m[goModCacheName] = []string{"go.mod", "go.sum"}
	}
	for _, l := range langs {
		for _, n := range l.Caches {
			m[n] = append(m[n], langInputFiles(l)...)
		}
	}
	return m
}

// WriteDepInputs (exported for the acceptance test) records what the shared caches of root were built from. A
// cache that any failed root maps to is left out (it may be incomplete, and a Run
// must then have a private writable one); the file is written whole, so an older
// record of that cache does not survive either.
func WriteDepInputs(root, src string, langs []LangWarm, failed []string) error {
	rec := map[string]depRecord{}
	incomplete := map[string]bool{}
	for _, l := range langs {
		if failedLang(failed, l) {
			for _, n := range l.Caches {
				incomplete[n] = true
			}
		}
	}
	for name, files := range dependencyInputs(src, langs) {
		if incomplete[name] {
			continue
		}
		slices.Sort(files)
		files = slices.Compact(files)
		if sum, _, ok := hashInputs(src, files); ok {
			rec[name] = depRecord{Files: files, Hash: sum}
		}
	}
	b, _ := json.Marshal(rec)
	return writeFileAtomic(filepath.Join(root, depInputsName), b)
}

// depInputsReadable reports whether version dir holds a parseable dep-inputs
// record (an empty one counts).
func depInputsReadable(dir string) bool {
	b, err := os.ReadFile(filepath.Join(dir, depInputsName))
	if err != nil {
		return false
	}
	var rec map[string]depRecord
	return json.Unmarshal(b, &rec) == nil
}

// depsUnchanged reports whether the checkout repo still has the dependency
// inputs the warm cache of version dir was built from. Without a record, or
// with anything unreadable, it is false: the Run then clones the cache.
func depsUnchanged(dir, repo, cache string) bool {
	b, err := os.ReadFile(filepath.Join(dir, depInputsName))
	if err != nil {
		return false
	}
	var rec map[string]depRecord
	if json.Unmarshal(b, &rec) != nil {
		return false
	}
	r, ok := rec[cache]
	if !ok || r.Hash == "" {
		return false
	}
	for _, f := range r.Files {
		if f == "" || path.IsAbs(f) || path.Clean(f) != f || f == ".." || strings.HasPrefix(f, "../") {
			return false
		}
	}
	sum, _, ok := hashInputs(repo, r.Files)
	return ok && sum == r.Hash
}
