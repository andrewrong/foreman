package model

import (
	"sort"
	"strings"
)

// Profile is one language profile (D-020, D-135, spec/design/profiles.yaml):
// the machine-read part of profiles/<lang>/profile.toml plus the short rules
// of rules.md. The profiles package loads it; stages receive it as a value.
type Profile struct {
	Lang        string
	Markers     []string // manifest file names; their directory is a root
	RequireAlso []string // files that must sit next to a marker for it to count
	// FoldNested: a marker below another root of the language belongs to that
	// root (a cargo workspace member), it is not a root itself (D-346).
	FoldNested bool
	Exts       []string
	Generated  []string // globs, relative to the repository root
	Tools      []string // tools mise.toml must declare (OB-9)
	// ToolEnv names variables the declared tools need at run time (rustup's
	// RUSTUP_HOME): taken from `mise env --json`, handed to the command, and their
	// directories made readable. A cache variable of the profile wins over it.
	ToolEnv []string
	L0      [][]string
	Full    [][]string
	FullOn  []string // globs relative to the root
	// Prepare runs before the L0 commands of a root (e.g. install from the
	// warmed offline store); Warm fills the caches with network access.
	Prepare [][]string
	Warm    [][]string
	// Fetch downloads a requirement's own dependencies when it upgrades tools
	// (D-549). It must run no dependency code; only pnpm fetch qualifies.
	Fetch [][]string
	// Caches maps an environment variable to the cache directory it points at,
	// "cache/<project>/<name>"; <name> is the directory inside the warm cache.
	Caches map[string]string
	// OptionalTools maps a tool named in a command to the file kind that
	// declares it ("package.json", "pyproject"); a command naming a tool the
	// root does not declare is skipped.
	OptionalTools map[string]string
	Rules         string
}

// CacheName is the directory name inside the project's warm cache for the
// cache value of Caches ("cache/<project>/uv" gives "uv").
func CacheName(v string) string {
	if i := strings.LastIndex(v, "/"); i >= 0 {
		return v[i+1:]
	}
	return v
}

// ProfileByLang returns the profile of lang.
func ProfileByLang(ps []Profile, lang string) (Profile, bool) {
	for _, p := range ps {
		if p.Lang == lang {
			return p, true
		}
	}
	return Profile{}, false
}

// ProjectWide is the key of the Override entry that holds the project's own
// L0 commands (the [[ci]] l0 of D-167): they run in the checkout root on every
// check, whatever languages the step touched.
const ProjectWide = "*"

// ProfileOverride is the project's [profile.<lang>] table: nil means "use the
// profile's commands", a non-nil empty list switches the commands off.
type ProfileOverride struct {
	L0   *[][]string
	Full *[][]string
	// Roots, when non-empty, limits the language to these root directories
	// (repository-relative); ExcludeRoots drops roots from it (D-201).
	Roots, ExcludeRoots []string
}

// LangBase is the base L0 of one language (OB-13).
type LangBase struct {
	OK     bool
	Detail string // the failing command and a note, or why it did not run
}

// golangci-lint keeps a cache of its own, warmed and cloned like the language
// profiles' (D-656).
const (
	LintCacheEnv = "GOLANGCI_LINT_CACHE"
	LintCacheDir = "golangci-lint"
)

// LangCaches maps the cache variables of golangci-lint and of the profiles
// other than go to their directory names in the project cache (go keeps its own
// gocache/gomodcache).
func LangCaches(ps []Profile) map[string]string {
	out := map[string]string{LintCacheEnv: LintCacheDir}
	for _, p := range ps {
		if p.Lang == "go" {
			continue
		}
		for v, dir := range p.Caches {
			out[v] = CacheName(dir)
		}
	}
	return out
}

// ToolEnv is the sorted union of the profiles' tool_env variable names.
func ToolEnv(ps []Profile) []string {
	set := map[string]bool{}
	for _, p := range ps {
		for _, v := range p.ToolEnv {
			set[v] = true
		}
	}
	out := make([]string, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}
