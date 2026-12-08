package model

import (
	"path"
	"sort"
	"strings"
)

// ThresholdFiles is the number of tracked files below which a language that
// has no manifest anywhere is only reported (profiles.yaml common.threshold).
const ThresholdFiles = 5

// Root is one language root: the directory of a manifest file ("." for the
// repository root).
type Root struct {
	Lang string `json:"lang"`
	Dir  string `json:"dir"`
}

// Rel returns f relative to the root, and whether f is inside it.
func (r Root) Rel(f string) (string, bool) {
	if r.Dir == "." {
		return f, true
	}
	if strings.HasPrefix(f, r.Dir+"/") {
		return f[len(r.Dir)+1:], true
	}
	return "", false
}

// Unlisted is a language the tracked files show that is not (fully) covered
// by a profile root.
type Unlisted struct {
	Lang     string   `json:"lang"`
	Files    int      `json:"files"`
	Manifest bool     `json:"manifest"` // a manifest of it exists
	Dirs     []string `json:"dirs,omitempty"`
}

// Detection is the result of OB-18 for one tree.
type Detection struct {
	Roots []Root `json:"roots"`
	// NoProfile are languages with no profile that need one: they have a
	// manifest or at least ThresholdFiles files.
	NoProfile []Unlisted `json:"no_profile,omitempty"`
	// NoRoot are profiled languages with at least ThresholdFiles files but no
	// manifest: no L0 can run for them.
	NoRoot []Unlisted `json:"no_root,omitempty"`
	// Reported are languages below the threshold with no manifest: reported
	// only (scattered scripts).
	Reported []Unlisted `json:"reported,omitempty"`
}

// Langs returns the languages that have a root, sorted.
func (d Detection) Langs() []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range d.Roots {
		if !seen[r.Lang] {
			seen[r.Lang] = true
			out = append(out, r.Lang)
		}
	}
	sort.Strings(out)
	return out
}

// RootsOf returns the roots of lang.
func (d Detection) RootsOf(lang string) []Root {
	var out []Root
	for _, r := range d.Roots {
		if r.Lang == lang {
			out = append(out, r)
		}
	}
	return out
}

// Owner returns the root a tracked file belongs to: the nearest root of the
// language its extension names, unless the file is generated (by the profile's
// globs or by generated, the .gitattributes test; nil means none). ok is false
// for files of no profiled language.
func Owner(ps []Profile, roots []Root, generated func(string) bool, f string) (Root, bool) {
	if generated != nil && generated(f) {
		return Root{}, false
	}
	var best Root
	found := false
	for _, p := range ps {
		if !hasExt(p.Exts, f) || matchAny(p.Generated, f) {
			continue
		}
		for _, r := range roots {
			if r.Lang != p.Lang {
				continue
			}
			if _, in := r.Rel(f); in && (!found || len(r.Dir) > len(best.Dir)) {
				best, found = r, true
			}
		}
	}
	return best, found
}

func hasExt(exts []string, f string) bool {
	return contains(exts, path.Ext(f))
}

func matchAny(globs []string, f string) bool {
	for _, g := range globs {
		if MatchGlob(g, f) {
			return true
		}
	}
	return false
}

// otherLangs are languages foreman has no profile for: how to spot them.
func otherLangs() (exts map[string]string, manifests map[string]string) {
	return map[string]string{".java": "java", ".kt": "kotlin", ".swift": "swift", ".rb": "ruby",
			".js": "javascript", ".mjs": "javascript", ".cjs": "javascript", ".jsx": "javascript",
			".c": "c", ".h": "c", ".cc": "cpp", ".cpp": "cpp", ".cs": "csharp", ".php": "php"},
		map[string]string{"pom.xml": "java", "build.gradle": "java", "build.gradle.kts": "java",
			"Gemfile": "ruby", "Package.swift": "swift", "composer.json": "php", "CMakeLists.txt": "cpp"}
}

// GeneratedFunc builds the "is this path generated" test from the repository's
// root .gitattributes: linguist-generated (or =true) marks, "-linguist-generated"
// or =false unmarks; later lines win like in git. It returns nil when no line
// says anything about linguist-generated.
func GeneratedFunc(gitattributes string) func(string) bool {
	type rule struct {
		glob string
		on   bool
	}
	var rules []rule
	for _, line := range strings.Split(gitattributes, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		on, seen := false, false
		for _, a := range fields[1:] {
			switch a {
			case "linguist-generated", "linguist-generated=true":
				on, seen = true, true
			case "-linguist-generated", "linguist-generated=false":
				on, seen = false, true
			}
		}
		if !seen {
			continue
		}
		g := strings.TrimPrefix(fields[0], "/")
		switch {
		case strings.HasSuffix(g, "/"):
			g += "**"
		case !strings.Contains(fields[0], "/"):
			g = "**/" + g
		}
		rules = append(rules, rule{g, on})
	}
	if len(rules) == 0 {
		return nil
	}
	return func(f string) bool {
		gen := false
		for _, r := range rules {
			if MatchGlob(r.glob, f) || MatchGlob(r.glob+"/**", f) {
				gen = r.on
			}
		}
		return gen
	}
}

// Detect finds the languages and roots of a tree (OB-18): files are the
// tracked files (slash-separated, repository-relative); gitattributes is the
// content of the root .gitattributes (may be empty). Generated files count
// neither as evidence of a language nor as changes.
func Detect(ps []Profile, files []string, gitattributes string) Detection {
	gen := GeneratedFunc(gitattributes)
	set := map[string]bool{}
	for _, f := range files {
		set[f] = true
	}
	d := Detection{Roots: findRoots(ps, files, set, gen)}
	t := tally{ps: ps, roots: d.Roots, set: set, count: map[string]int{}, dirs: map[string]map[string]bool{}, manifest: map[string]bool{}}
	for _, f := range files {
		if gen == nil || !gen(f) {
			t.file(f)
		}
	}
	d.classify(ps, t.count, t.dirs, t.manifest)
	return d
}

// findRoots returns the directories of the manifest files, sorted.
func findRoots(ps []Profile, files []string, set map[string]bool, gen func(string) bool) []Root {
	var roots []Root
	for _, p := range ps {
		var mine []Root
		for _, f := range files {
			if !contains(p.Markers, path.Base(f)) || (gen != nil && gen(f)) {
				continue
			}
			dir := path.Dir(f)
			ok := true
			for _, need := range p.RequireAlso {
				ok = ok && set[join(dir, need)]
			}
			if ok {
				mine = append(mine, Root{Lang: p.Lang, Dir: dir})
			}
		}
		if p.FoldNested {
			mine = outermost(mine)
		}
		roots = append(roots, mine...)
	}
	sort.Slice(roots, func(i, j int) bool {
		if roots[i].Lang != roots[j].Lang {
			return roots[i].Lang < roots[j].Lang
		}
		return roots[i].Dir < roots[j].Dir
	})
	return roots
}

// outermost drops the roots that lie below another root of the list: the
// members of a workspace (fold_nested, D-346).
func outermost(roots []Root) []Root {
	var out []Root
	for _, r := range roots {
		nested := false
		for _, o := range roots {
			if o != r {
				if _, in := o.Rel(r.Dir); in {
					nested = true
				}
			}
		}
		if !nested {
			out = append(out, r)
		}
	}
	return out
}

// tally counts, per language, the non-generated files and the manifests seen.
type tally struct {
	ps       []Profile
	roots    []Root
	set      map[string]bool
	count    map[string]int
	dirs     map[string]map[string]bool
	manifest map[string]bool
}

func (t *tally) note(lang, f string) {
	t.count[lang]++
	if t.dirs[lang] == nil {
		t.dirs[lang] = map[string]bool{}
	}
	t.dirs[lang][path.Dir(f)] = true
}

func (t *tally) file(f string) {
	oexts, omarks := otherLangs()
	if l, ok := omarks[path.Base(f)]; ok {
		t.manifest[l] = true
	}
	inTS := underRoot(t.roots, "typescript", f)
	if path.Base(f) == "package.json" && !t.set[join(path.Dir(f), "tsconfig.json")] && !inTS && !aboveRoot(t.roots, "typescript", path.Dir(f)) {
		t.manifest["javascript"] = true // package.json without tsconfig.json: not typescript
	}
	if o, ok := Owner(t.ps, t.roots, nil, f); ok {
		t.note(o.Lang, f)
		return
	}
	for _, p := range t.ps {
		if hasExt(p.Exts, f) && !matchAny(p.Generated, f) {
			t.note(p.Lang, f)
			return
		}
	}
	// Plain .js files inside a typescript root are tool configs, not a language.
	if l, ok := oexts[path.Ext(f)]; ok && !(l == "javascript" && inTS) {
		t.note(l, f)
	}
}

// classify sorts the languages seen without a root into NoProfile, NoRoot and
// Reported.
func (d *Detection) classify(ps []Profile, count map[string]int, dirs map[string]map[string]bool, manifest map[string]bool) {
	rooted := map[string]bool{}
	for _, r := range d.Roots {
		rooted[r.Lang] = true
	}
	profiled := map[string]bool{}
	for _, p := range ps {
		profiled[p.Lang] = true
	}
	langs := map[string]bool{}
	for l := range count {
		langs[l] = true
	}
	for l := range manifest {
		langs[l] = true
	}
	for l := range langs {
		if rooted[l] {
			continue
		}
		u := Unlisted{Lang: l, Files: count[l], Manifest: manifest[l], Dirs: sortedTop(dirs[l], 5)}
		switch {
		case !profiled[l] && (u.Manifest || u.Files >= ThresholdFiles):
			d.NoProfile = append(d.NoProfile, u)
		case profiled[l] && u.Files >= ThresholdFiles:
			d.NoRoot = append(d.NoRoot, u)
		default:
			d.Reported = append(d.Reported, u)
		}
	}
	for _, s := range [][]Unlisted{d.NoProfile, d.NoRoot, d.Reported} {
		sort.Slice(s, func(i, j int) bool { return s[i].Lang < s[j].Lang })
	}
}

// aboveRoot reports whether dir is a proper ancestor of a root of lang (a
// workspace's own package.json).
func aboveRoot(roots []Root, lang, dir string) bool {
	for _, r := range roots {
		if r.Lang == lang && r.Dir != dir && (dir == "." || strings.HasPrefix(r.Dir, dir+"/")) {
			return true
		}
	}
	return false
}

func underRoot(roots []Root, lang, f string) bool {
	for _, r := range roots {
		if _, in := r.Rel(f); in && r.Lang == lang {
			return true
		}
	}
	return false
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func join(dir, name string) string {
	if dir == "." {
		return name
	}
	return dir + "/" + name
}

func sortedTop(m map[string]bool, n int) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	if len(out) > n {
		out = out[:n]
	}
	return out
}
