package nodemods

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// KindNpm marks a unit captured from an npm ci. Unlike a pnpm unit it is never
// linked: a check clones it into its checkout (D-554).
const KindNpm = "npm"

// ErrNoUnit says the record holds no npm unit for the root: nothing to report.
var ErrNoUnit = errors.New("nodemods: no npm unit for this root")

// npmLocks are the lock files npm ci installs from.
func npmLocks() []string { return []string{"package-lock.json", "npm-shrinkwrap.json"} }

// MakeNpmPlan works out the unit for the npm ci run in root (repository
// relative). tool identifies the node and npm that install (it is part of the
// hash). ok is false without a lock file, a tool, a safely readable input, or
// when a workspace is not a plain directory inside the checkout.
func MakeNpmPlan(src, root string, extra []string, tool string) (p Plan, ok bool) {
	if tool == "" {
		return Plan{}, false
	}
	base := ""
	for d := path.Clean(root); ; d = path.Dir(d) {
		found := false
		for _, l := range npmLocks() {
			_, present, err := ReadInput(src, path.Join(d, l))
			if err != nil {
				return Plan{}, false
			}
			found = found || present
		}
		if found {
			base = d
			break
		}
		if d == "." || d == "/" {
			return Plan{}, false
		}
	}
	if !validRel(base) {
		return Plan{}, false
	}
	ws, ok := workspaceDirs(src, base)
	if !ok {
		return Plan{}, false
	}
	files := slices.Clone(extra)
	for _, n := range append([]string{"package.json", ".npmrc"}, npmLocks()...) {
		files = append(files, path.Join(base, n))
	}
	for _, m := range ws {
		files = append(files, path.Join(base, m, "package.json"), path.Join(base, m, ".npmrc"))
	}
	slices.Sort(files)
	files = slices.Compact(files)
	sum, _, ok := HashInputs(src, files)
	if !ok {
		return Plan{}, false
	}
	return Plan{Kind: KindNpm, Base: base, Members: append([]string{"."}, ws...), Workspaces: ws, Files: files, Hash: npmHash(sum, tool)}, true
}

func npmHash(inputs, tool string) string {
	h := sha256.Sum256([]byte("npm\x00" + tool + "\x00" + inputs))
	return hex.EncodeToString(h[:])
}

// workspaceDirs expands the workspaces of base/package.json into the real
// directories (with a package.json) they name, relative to base and sorted.
// ok is false for a pattern this cannot place safely.
func workspaceDirs(src, base string) ([]string, bool) {
	data, present, err := ReadInput(src, path.Join(base, "package.json"))
	if err != nil {
		return nil, false
	}
	if !present {
		return nil, true
	}
	pats, ok := workspacePatterns(data)
	if !ok {
		return nil, false
	}
	root := filepath.Join(src, filepath.FromSlash(base))
	var out []string
	for _, pat := range pats {
		pat = path.Clean(pat)
		if !validRel(pat) || strings.Contains(pat, "**") {
			return nil, false
		}
		hits, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(pat)))
		if err != nil {
			return nil, false
		}
		for _, h := range hits {
			rel, ok := workspaceHit(src, root, base, h)
			if !ok {
				return nil, false
			}
			out = append(out, rel...)
		}
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out)+1 > maxMembers {
		return nil, false
	}
	for i, m := range out {
		for _, o := range out[:i] {
			if strings.HasPrefix(m, o+"/") {
				return nil, false
			}
		}
	}
	return out, true
}

// workspacePatterns reads the workspaces of a package.json (an array, or an
// object with packages).
func workspacePatterns(data []byte) (pats []string, ok bool) {
	var doc struct {
		Workspaces json.RawMessage `json:"workspaces"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return nil, false
	}
	if len(doc.Workspaces) == 0 || string(doc.Workspaces) == "null" {
		return nil, true
	}
	if json.Unmarshal(doc.Workspaces, &pats) == nil {
		return pats, true
	}
	var obj struct {
		Packages []string `json:"packages"`
	}
	return obj.Packages, json.Unmarshal(doc.Workspaces, &obj) == nil
}

// workspaceHit names the workspace a glob hit h is, relative to base: none for a
// file or a link or a directory without package.json, ok false when it cannot be
// placed safely.
func workspaceHit(src, root, base, h string) (rel []string, ok bool) {
	r, err := filepath.Rel(root, h)
	if err != nil || !validRel(filepath.ToSlash(r)) {
		return nil, false
	}
	r = filepath.ToSlash(r)
	if !walkReal(src, h) {
		return nil, true
	}
	_, has, err := ReadInput(src, path.Join(base, r, "package.json"))
	if err != nil {
		return nil, false
	}
	if has {
		return []string{r}, true
	}
	return nil, true
}

// CloneNpm puts the stored npm unit of root into checkout as private copies made
// by clone (clonefile: one volume, no byte copy). It succeeds only when the unit
// was installed from exactly the inputs, workspaces and tool the checkout has,
// every part is stored, and every position is free; otherwise, or when a clone
// fails, whatever it made is removed and an error says why, so the caller runs
// npm ci. ErrNoUnit means there was nothing to try.
func CloneNpm(ver, checkout, root, tool string, clone func(src, dst string) error) error {
	rec, _ := LoadRecord(ver)
	var u Unit
	found := false
	for k, v := range rec {
		if path.Clean(filepath.ToSlash(k)) == path.Clean(filepath.ToSlash(root)) && v.Kind == KindNpm {
			u, found = v, true
		}
	}
	if !found {
		return ErrNoUnit
	}
	if tool == "" {
		return errors.New("no node/npm identity")
	}
	if !unitValid(ver, u) {
		return errors.New("stored tree is missing or incomplete")
	}
	sum, _, ok := HashInputs(checkout, u.Files)
	if !ok || npmHash(sum, tool) != u.Hash {
		return errors.New("inputs or node/npm differ from the warmed ones")
	}
	if ws, ok := workspaceDirs(checkout, u.Base); !ok || !slices.Equal(ws, u.Workspaces) {
		return errors.New("workspaces differ from the warmed ones")
	}
	pos := positions(checkout, u)
	for _, nm := range pos {
		if !walkReal(checkout, filepath.Dir(nm)) {
			return fmt.Errorf("%s is not reachable without a link", filepath.Dir(nm))
		}
		fi, err := os.Lstat(nm)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err == nil && fi.IsDir():
			if es, _ := os.ReadDir(nm); len(es) > 0 {
				return fmt.Errorf("%s already has content", nm)
			}
		default:
			return fmt.Errorf("%s is not a plain directory", nm)
		}
	}
	var made []string
	for i, nm := range pos {
		if err := os.Remove(nm); err != nil && !errors.Is(err, fs.ErrNotExist) {
			removeAll(made)
			return err
		}
		made = append(made, nm)
		from := filepath.Join(ver, StoreDir, u.Dir, filepath.FromSlash(u.Members[i]), "node_modules")
		if err := clone(from, nm); err != nil {
			removeAll(made)
			return fmt.Errorf("clone %s: %w", u.Members[i], err)
		}
	}
	return nil
}

// removeAll deletes trees a clone made, read-only parts included.
func removeAll(paths []string) {
	for _, p := range paths {
		_ = filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(q, 0o755)
			}
			return nil
		})
		_ = os.RemoveAll(p)
	}
}
