package policy

import (
	"path/filepath"
	"slices"
	"strings"
)

// Warm is the leased version of the project's warm cache a Run reads (D-178).
// The launcher builds it per Run after taking the lease, so the policy a
// caller made with New stays valid for every Run.
type Warm struct {
	// Dir is the leased version directory (a resolved path under
	// ProjectCacheDir). It is allowRead and, being below ProjectCacheDir,
	// denyWrite: no sandboxed process can change what another Run reads.
	Dir string
	// Shared names the caches the Run uses in place, read-only, from Dir
	// instead of a private clone (gomodcache, pnpm-store).
	Shared []string
	// ProgExe is the foreman binary that serves GOCACHEPROG (allowRead);
	// empty: GOCACHE is a plain private directory.
	ProgExe string
	// ReadDirs are further directories of the cache master the Run reads (not
	// writes): the requirement's venv of a changed uv.lock (D-592).
	ReadDirs []string
}

// SharedCaches are the caches a Run may use read-only from the warm version.
func SharedCaches() []string { return []string{"gomodcache", "pnpm-store"} }

// WithWarm returns p reading the warm cache version w.
func (p Policy) WithWarm(w Warm) Policy {
	w.Shared = slices.Clone(w.Shared)
	p.in.warm = w
	return p
}

// WithReadDir returns p that may also read dir, a directory of the cache
// master (D-592). It stays denyWrite.
func (p Policy) WithReadDir(dir string) Policy {
	p.in.warm.ReadDirs = append(slices.Clone(p.in.warm.ReadDirs), dir)
	return p
}

// ForVenvBuild returns a policy for building the requirement venv at dir
// (D-592): the venv is the one writable part besides the session repo and the
// run tmp, and no cache master or leased version is involved, like the
// language warm-ups.
func (p Policy) ForVenvBuild(dir string) Policy {
	p.in.ProjectCacheDir, p.in.warm, p.in.reqCache = "", Warm{}, ""
	dirs := map[string]string{}
	for k, v := range p.in.CacheDirs {
		dirs[k] = v
	}
	dirs["uv-venv"] = dir
	p.in.CacheDirs = dirs
	p.in.DenyWrite = slices.DeleteFunc(slices.Clone(p.in.DenyWrite), func(d string) bool { // the master holds dir
		rel, err := filepath.Rel(d, dir)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	})
	return p
}

// WithReqCache returns p cloning its language caches from dir, a requirement's
// own download (D-549), in preference to the warm version. "" is none.
func (p Policy) WithReqCache(dir string) Policy {
	p.in.reqCache = dir
	return p
}

// ReqCacheDir is the requirement's own cache directory, "" when it has none.
func (p Policy) ReqCacheDir() string { return p.in.reqCache }

// WarmDir is the leased warm version directory, "" when the Run has none.
func (p Policy) WarmDir() string { return p.in.warm.Dir }

// GoCacheBase is the read-only base of the GOCACHEPROG overlay: the warm
// version's Go build cache, "" when GOCACHE is just the private directory.
func (p Policy) GoCacheBase() string {
	if p.in.warm.Dir == "" || p.in.warm.ProgExe == "" {
		return ""
	}
	return filepath.Join(p.in.warm.Dir, "gocache")
}

// GoCacheProg is the GOCACHEPROG command, "" when there is none.
func (p Policy) GoCacheProg() string {
	if p.GoCacheBase() == "" {
		return ""
	}
	return p.in.warm.ProgExe + " " + FlagGoCacheProg
}

// FlagGoCacheProg selects the hidden GOCACHEPROG mode of the foreman binary.
const FlagGoCacheProg = "-foreman-gocacheprog"

// EnvGoCacheBase carries the read-only base directory to the helper.
const EnvGoCacheBase = "FOREMAN_GOCACHE_BASE"

// sharedDir is where cache name is used in place, "" when the Run clones it.
func (p Policy) sharedDir(name string) string {
	if p.in.warm.Dir != "" && slices.Contains(p.in.warm.Shared, name) {
		return filepath.Join(p.in.warm.Dir, name)
	}
	return ""
}

// IsShared reports whether cache name is read in place from the warm version.
func (p Policy) IsShared(name string) bool { return p.sharedDir(name) != "" }

// quotable reports whether s may sit in a GOCACHEPROG command unquoted.
func quotable(s string) bool { return !strings.ContainsAny(s, " \t\"'\\") }
