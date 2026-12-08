package launch

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// Facts about a checkout that language profiles need (D-135), read from files
// foremand exports itself: the tracked tree, the package manager, the tools
// mise.toml declares and the optional tools a root declares.

// workDir resolves a working directory given relative to repo and refuses one
// that leaves it.
func workDir(repo, rel string) (string, error) {
	if rel == "" || rel == "." {
		return repo, nil
	}
	dir := filepath.Join(repo, rel)
	back, err := filepath.Rel(repo, dir)
	if err != nil || back == ".." || strings.HasPrefix(back, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("launch: working directory %q is outside the repo", rel)
	}
	return dir, nil
}

// TreeFiles lists the regular files below dir, slash-separated and relative to
// it, skipping .git. The checkout of a head is an export, so every file in it
// is tracked.
func TreeFiles(dir string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if d.Type().IsRegular() {
			rel, rerr := filepath.Rel(dir, p)
			if rerr != nil {
				return rerr
			}
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	return out, err
}

// PackageManager is the {pm} of a typescript root: the name part of the
// packageManager field ("pnpm@9.1.0" gives pnpm) of the package.json of rootDir
// or, for a workspace package, of the nearest ancestor up to the repository
// root; npm when none names one. A directory whose only node lockfile is a
// bun.lock or bun.lockb and that names no packageManager is bun's (D-349).
func PackageManager(repo, rootDir string) string {
	dir := rootDir
	for {
		if raw, err := os.ReadFile(filepath.Join(repo, dir, "package.json")); err == nil {
			var pj struct {
				PackageManager string `json:"packageManager"`
			}
			if json.Unmarshal(raw, &pj) == nil && pj.PackageManager != "" {
				name, _, _ := strings.Cut(pj.PackageManager, "@")
				if name == "npm" || name == "pnpm" || name == "yarn" || name == "bun" {
					return name
				}
			} else if onlyBunLock(filepath.Join(repo, dir)) {
				return "bun"
			}
		}
		if dir == "." || dir == "" {
			return "npm"
		}
		dir = path.Dir(filepath.ToSlash(dir))
	}
}

// onlyBunLock reports whether dir has a bun.lock or bun.lockb and no lockfile
// of another node package manager.
func onlyBunLock(dir string) bool {
	has := func(names ...string) bool {
		for _, n := range names {
			if _, err := os.Stat(filepath.Join(dir, n)); err == nil {
				return true
			}
		}
		return false
	}
	return has("bun.lock", "bun.lockb") && !has("package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock")
}

// DeclaresTool reports whether the root at rootDir declares tool, by file kind:
// "package.json" looks in dependencies and devDependencies, "pyproject" for the
// tool as a requirement string anywhere in pyproject.toml. An unreadable file
// declares nothing.
func DeclaresTool(repo, rootDir, kind, tool string) bool {
	switch kind {
	case "package.json": // the root's own, then its workspace ancestors'
		for dir := rootDir; ; dir = path.Dir(filepath.ToSlash(dir)) {
			if jsonDeclares(filepath.Join(repo, dir, "package.json"), tool) {
				return true
			}
			if dir == "." || dir == "" {
				return false
			}
		}
	case "pyproject":
		raw, err := os.ReadFile(filepath.Join(repo, rootDir, "pyproject.toml"))
		if err != nil {
			return false
		}
		// A requirement string starts with the (normalised) name: "ruff>=0.5", "pytest[x]".
		re := regexp.MustCompile(`(?m)["']\s*` + regexp.QuoteMeta(tool) + `\s*(?:[<>=!~;\[\s"']|$)`)
		return re.Match(raw)
	}
	return false
}

var miseKeyRE = regexp.MustCompile(`^\s*(?:"([^"]+)"|'([^']+)'|([A-Za-z0-9_.:/@-]+))\s*=`)

// DeclaredTools returns the tools the project's mise.toml declares ([tools]
// keys; a key like "npm:pnpm" or "aqua:astral-sh/uv" also counts under its last
// element), D-085. The map is empty, not nil, when there is no mise file.
func DeclaredTools(dir string) map[string]bool {
	out := map[string]bool{}
	for _, f := range miseProjectFiles() {
		if raw, err := os.ReadFile(filepath.Join(dir, f)); err == nil {
			for t := range ParseMiseTools(string(raw)) {
				out[t] = true
			}
		}
	}
	return out
}

// ParseMiseTools returns the [tools] keys of one mise.toml (see DeclaredTools).
func ParseMiseTools(content string) map[string]bool {
	out := map[string]bool{}
	inTools := false
	for _, line := range strings.Split(content, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			inTools = t == "[tools]"
			continue
		}
		if m := miseKeyRE.FindStringSubmatch(line); inTools && m != nil {
			name := m[1] + m[2] + m[3]
			out[name] = true
			if i := strings.LastIndexAny(name, ":/"); i >= 0 {
				out[name[i+1:]] = true
			}
		}
	}
	return out
}

// CheckMise asks src whether the tools of a mise.toml with the given content
// resolve to installed versions (OB-9). The file is written to a temporary
// directory under tmpRoot; a nil src checks nothing.
func CheckMise(ctx context.Context, src ToolchainSource, tmpRoot, content string) error {
	if src == nil {
		return nil
	}
	dir, err := os.MkdirTemp(tmpRoot, "onboard-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "mise.toml"), []byte(content), 0o600); err != nil {
		return err
	}
	_, err = src.Toolchain(ctx, dir)
	return err
}

// WarmCacheHas reports whether the warm cache of master holds the directory
// name; with name "" whether master was warmed at all.
func WarmCacheHas(master, name string) bool {
	if name == "" {
		return WarmedCommit(master) != ""
	}
	_, err := os.Stat(filepath.Join(master, warmDirName, name))
	return err == nil
}

// WarmNotes returns the language warm-ups that failed in the warm-up master
// holds, by language ("<lang> <dir>: <reason>" lines joined).
func WarmNotes(master string) map[string]string {
	out := map[string]string{}
	raw, err := os.ReadFile(filepath.Join(master, warmDirName, langFailedName))
	if err != nil {
		return out
	}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		lang, _, _ := strings.Cut(line, " ")
		if lang != "" {
			out[lang] += line + " "
		}
	}
	return out
}

func jsonDeclares(file, tool string) bool {
	raw, err := os.ReadFile(file)
	if err != nil {
		return false
	}
	var pj struct {
		Deps    map[string]json.RawMessage `json:"dependencies"`
		DevDeps map[string]json.RawMessage `json:"devDependencies"`
	}
	if json.Unmarshal(raw, &pj) != nil {
		return false
	}
	_, a := pj.Deps[tool]
	_, b := pj.DevDeps[tool]
	return a || b
}
