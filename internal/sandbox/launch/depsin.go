package launch

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/sandbox/nodemods"
)

// D-178: a cache is read in place only while the checkout still has the
// dependency inputs the warm-up built it from. The warm-up records, per shared
// cache, the files that decide its content and their hash (depInputsName); a
// Run compares that with its own checkout and, when they differ or cannot be
// read, uses a private writable clone of that cache, as before D-178 (a session
// that adds a module or a package needs a writable cache).
const (
	depInputsName = "dep-inputs"
)

type depRecord struct {
	Files []string `json:"files"`
	Hash  string   `json:"hash"`
}

// rootInputNames are the toolchain and package-manager files at the repository
// root that change what any language cache holds.
func rootInputNames() []string {
	return []string{"mise.toml", ".tool-versions", ".python-version", ".node-version", "pnpm-workspace.yaml", ".npmrc", "bunfig.toml"}
}

// langInputFiles are the repository-relative input files of a language root.
func langInputFiles(l LangWarm) []string {
	var out []string
	for _, n := range langInputNames() {
		out = append(out, path.Join(l.Dir, n))
	}
	// The lockfile of a workspace sits above its package root (web/ under the
	// repository root): it decides the dependencies too (D-558).
	for d := path.Clean(l.Dir); d != "." && d != "/"; {
		d = path.Dir(d)
		for _, n := range []string{"pnpm-lock.yaml", "package-lock.json", "npm-shrinkwrap.json", "yarn.lock", "bun.lock", "bun.lockb", "uv.lock", "Cargo.lock"} {
			out = append(out, path.Join(d, n))
		}
	}
	out = append(out, rootInputNames()...)
	slices.Sort(out)
	return slices.Compact(out)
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
		if sum, _, ok := nodemods.HashInputs(src, files); ok {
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

// depsCompare compares the checkout repo with the dependency inputs the warm
// cache of version dir was built from: known is whether the record names the
// cache validly, same whether repo has exactly those inputs. No record, no
// entry or an unreadable input is not known: a requirement never downloads on
// a guess (D-558), and a Run then clones the cache (D-178).
func depsCompare(dir, repo, cache string) (known, same bool) {
	var rec map[string]depRecord
	b, err := os.ReadFile(filepath.Join(dir, depInputsName))
	if err != nil || json.Unmarshal(b, &rec) != nil {
		return false, false
	}
	r, ok := rec[cache]
	if !ok || r.Hash == "" {
		return false, false
	}
	for _, f := range r.Files {
		if f == "" || path.IsAbs(f) || path.Clean(f) != f || f == ".." || strings.HasPrefix(f, "../") {
			return false, false
		}
	}
	sum, _, ok := nodemods.HashInputs(repo, r.Files)
	return ok, sum == r.Hash
}
