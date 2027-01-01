package nodemods

import (
	"bytes"
	"errors"
	"io"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// maxMembers bounds the workspace members of one unit.
const maxMembers = 64

// Plan says which trees one pnpm install of a language root produces and which
// files decide their content.
type Plan struct {
	// Kind is KindNpm for an npm unit; empty for pnpm.
	Kind string
	// Workspaces are the npm workspace directories relative to Base.
	Workspaces []string
	// Base is the workspace root (the directory of pnpm-lock.yaml), relative to
	// the repository root; "." for the repository root itself.
	Base string
	// Members are the workspace members relative to Base, "." first: each has
	// its own node_modules next to its package.json.
	Members []string
	// Files are the repository-relative inputs; Hash covers them (and extra).
	Files []string
	Hash  string
}

// MakePlan works out the unit for the pnpm install run in root (repository
// relative). extra are further input files the caller wants in the hash (the
// language root's own names). ok is false for anything that is not a plain
// pnpm workspace that can be placed again: no lockfile, an unreadable input, a
// pattern or nested member, a path that is not a clean relative one.
func MakePlan(src, root string, extra []string) (p Plan, ok bool) {
	base := ""
	for d := path.Clean(root); ; d = path.Dir(d) {
		_, present, err := ReadInput(src, path.Join(d, "pnpm-lock.yaml"))
		if err != nil {
			return Plan{}, false
		}
		if present {
			base = d
			break
		}
		if d == "." || d == "/" {
			return Plan{}, false
		}
	}
	lock, _, err := ReadInput(src, path.Join(base, "pnpm-lock.yaml"))
	if err != nil || !validRel(base) {
		return Plan{}, false
	}
	members, ok := lockMembers(lock)
	if !ok {
		return Plan{}, false
	}
	files := slices.Clone(extra)
	for _, n := range []string{"pnpm-lock.yaml", "pnpm-workspace.yaml", "package.json", ".npmrc"} {
		files = append(files, path.Join(base, n))
	}
	for _, m := range members {
		if m != "." {
			files = append(files, path.Join(base, m, "package.json"), path.Join(base, m, ".npmrc"))
		}
	}
	slices.Sort(files)
	files = slices.Compact(files)
	sum, _, ok := HashInputs(src, files)
	if !ok {
		return Plan{}, false
	}
	return Plan{Base: base, Members: members, Files: files, Hash: sum}, true
}

// lockMembers returns the workspace members of a pnpm lockfile (its importers).
// pnpm 12 writes the lockfile as several YAML documents (the first holds only
// the importer "." of its own install, the workspace importers follow), so the
// importers of every document count (D-557). A single-project lockfile without
// importers has the one member ".".
func lockMembers(lock []byte) ([]string, bool) {
	seen := map[string]bool{}
	dec := yaml.NewDecoder(bytes.NewReader(lock))
	for {
		var doc struct {
			Importers map[string]yaml.Node `yaml:"importers"`
		}
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, false
		}
		for m := range doc.Importers {
			seen[m] = true
		}
	}
	members := []string{"."}
	for m := range seen {
		if m != "." {
			members = append(members, m)
		}
	}
	slices.Sort(members[1:])
	if len(members) > maxMembers {
		return nil, false
	}
	for i, m := range members {
		if !validRel(m) || strings.ContainsAny(m, "*?[]{}!") {
			return nil, false
		}
		for _, o := range members[:i] {
			if o != "." && strings.HasPrefix(m, o+"/") {
				return nil, false // a member of a member cannot keep its position
			}
		}
	}
	return members, true
}

// validRel reports whether p is a clean relative path that stays inside the
// checkout and passes through no node_modules directory.
func validRel(p string) bool {
	if p == "" || path.IsAbs(p) || path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") || strings.ContainsRune(p, 0) {
		return false
	}
	return !slices.Contains(strings.Split(p, "/"), "node_modules")
}

// PlanFor is the unit the install of root produces; ok is false when it has none
// (neither pnpm nor npm ci, no lockfile, a workspace that cannot be placed again).
func PlanFor(src, root string, commands [][]string, extra []string, tool string) (Plan, bool) {
	switch {
	case slices.ContainsFunc(commands, func(argv []string) bool { return len(argv) > 0 && filepath.Base(argv[0]) == "pnpm" }):
		return MakePlan(src, root, extra)
	case NpmRoot(commands):
		return MakeNpmPlan(src, root, extra, tool)
	}
	return Plan{}, false
}
