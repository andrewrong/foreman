package nodemods

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	// RecordName is the per-version record of the captured units; a warm cache
	// without a readable one is not current (D-180), which is how a cache built
	// before it existed is extended in place.
	RecordName = "node-inputs"
	// StoreDir holds the units of a version: <version>/node-modules/<unit>/...
	StoreDir = "node-modules"
)

// Unit is the node_modules of one pnpm install, captured with its position.
type Unit struct {
	Base    string   `json:"base"`    // workspace root, repo-relative
	Members []string `json:"members"` // captured positions relative to Base, "." first
	Files   []string `json:"files"`   // inputs the unit was installed from
	Hash    string   `json:"hash"`
	Dir     string   `json:"dir"` // directory name below StoreDir
	// Fmt is unitFormat for a pnpm unit captured by the current code; units
	// stored before it have none and are never reused (D-557).
	Fmt int `json:"fmt,omitempty"`
	// Kind is KindNpm for a unit that is cloned, never linked (D-554).
	Kind       string   `json:"kind,omitempty"`
	Workspaces []string `json:"workspaces,omitempty"`
}

// unitFormat is the revision of how a pnpm unit is captured. 2: the members of
// every YAML document of the lockfile are captured (D-557); a unit of an older
// format may lack web/node_modules, so it is neither linked nor reused.
const unitFormat = 2

// pnpmUnitDir names the directory of a pnpm unit: the hash and the format, so a
// unit of another format never shares a directory with one of this format.
func pnpmUnitDir(hash string) string { return fmt.Sprintf("%s-f%d", hash[:16], unitFormat) }

// Current reports whether every stored pnpm unit of r has the current format;
// one that does not makes the version not current, so the next warm-up builds
// it again. A planned unit whose capture failed (no Dir) is not stored and does
// not count.
func (r Record) Current() bool {
	for _, u := range r {
		if u.Kind != KindNpm && u.Dir != "" && u.Fmt != unitFormat {
			return false
		}
	}
	return true
}

// Record maps a language root (LangWarm.Dir) to its captured unit.
type Record map[string]Unit

// LoadRecord reads the record of version dir ver; ok is false when it is
// missing or unreadable (an empty record is readable).
func LoadRecord(ver string) (Record, bool) {
	b, err := os.ReadFile(filepath.Join(ver, RecordName))
	if err != nil {
		return Record{}, false
	}
	r := Record{}
	if json.Unmarshal(b, &r) != nil || r == nil {
		return Record{}, false
	}
	return r, true
}

// SaveRecord replaces the record of ver (temp file and rename).
func SaveRecord(ver string, r Record) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(ver, ".tmp-")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(b)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), filepath.Join(ver, RecordName))
	}
	if werr != nil {
		os.Remove(tmp.Name())
	}
	return werr
}

// Captured reports whether r holds a unit of root made from exactly the inputs
// of p and still present in ver.
func (r Record) Captured(ver, root string, p Plan) bool {
	u, ok := r[root]
	return ok && u.Hash == p.Hash && unitValid(ver, u)
}

// Pending is the record entry of a planned root whose capture failed: it keeps
// the positions (so Sync can drop links of an older version there) but has no
// stored unit, so it is never Captured and the next warm-up retries.
func (p Plan) Pending() Unit {
	return Unit{Base: p.Base, Members: p.Members, Files: p.Files, Hash: p.Hash, Kind: p.Kind, Workspaces: p.Workspaces}
}

// Mover supplies the file operations of a capture (launch owns them).
type Mover struct {
	Clone     func(src, dst string) error // copy a tree when a rename crosses volumes
	RemoveAll func(path string)           // remove a tree, read-only parts included
}

// Capture moves the node_modules trees of p out of the checkout src into ver's
// store as one unit, keeping their positions relative to Base, so the relative
// links inside (web/node_modules -> ../node_modules/.pnpm) still resolve. A
// node_modules that is not a real directory, or a position reached through a
// link, fails the capture; the root's own node_modules must exist.
func Capture(src, ver string, p Plan, mv Mover) (Unit, error) {
	u := Unit{Base: p.Base, Files: p.Files, Hash: p.Hash, Dir: p.Hash[:16], Kind: p.Kind, Workspaces: p.Workspaces}
	if p.Kind != KindNpm {
		u.Dir, u.Fmt = pnpmUnitDir(p.Hash), unitFormat
	}
	store := filepath.Join(ver, StoreDir)
	dst := filepath.Join(store, u.Dir)
	if fi, err := os.Lstat(dst); err == nil && fi.IsDir() {
		for _, m := range p.Members {
			if isRealDir(filepath.Join(dst, m, "node_modules")) {
				u.Members = append(u.Members, m)
			}
		}
		if len(u.Members) == 0 || u.Members[0] != "." {
			return Unit{}, errors.New("nodemods: stored unit has no root node_modules")
		}
		return u, nil
	}
	if err := os.MkdirAll(store, 0o700); err != nil {
		return Unit{}, err
	}
	tmp, err := os.MkdirTemp(store, ".tmp-")
	if err != nil {
		return Unit{}, err
	}
	fail := func(err error) (Unit, error) { mv.RemoveAll(tmp); return Unit{}, err }
	for _, m := range p.Members {
		from := filepath.Join(src, filepath.FromSlash(p.Base), filepath.FromSlash(m))
		if !walkReal(src, from) {
			if m == "." {
				return fail(errors.New("nodemods: the workspace root is not reachable without a link"))
			}
			continue
		}
		tree := filepath.Join(from, "node_modules")
		if !isRealDir(tree) {
			if m == "." {
				return fail(errors.New("nodemods: no node_modules at the workspace root"))
			}
			continue
		}
		to := filepath.Join(tmp, filepath.FromSlash(m))
		if err := os.MkdirAll(to, 0o700); err != nil {
			return fail(err)
		}
		if err := move(tree, filepath.Join(to, "node_modules"), mv); err != nil {
			return fail(err)
		}
		u.Members = append(u.Members, m)
	}
	if err := os.Rename(tmp, dst); err != nil {
		return fail(err)
	}
	return u, nil
}

func move(from, to string, mv Mover) error {
	err := os.Rename(from, to)
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	if mv.Clone == nil {
		return fmt.Errorf("nodemods: %s is on another volume", from)
	}
	return mv.Clone(from, to)
}

// unitValid reports whether the unit u is stored in ver with all its members,
// every part a real directory (never a link): a Run links into it.
func unitValid(ver string, u Unit) bool {
	if (u.Kind != KindNpm && u.Fmt != unitFormat) || u.Dir == "" || u.Dir != filepath.Base(u.Dir) || u.Dir == "." || u.Dir == ".." || !validRel(u.Base) || len(u.Members) == 0 || u.Members[0] != "." {
		return false
	}
	dir := filepath.Join(ver, StoreDir, u.Dir)
	if !isRealDir(dir) {
		return false
	}
	for _, m := range u.Members {
		if !validRel(m) || !isRealDir(filepath.Join(dir, filepath.FromSlash(m), "node_modules")) {
			return false
		}
	}
	return true
}

func isRealDir(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.IsDir()
}

// walkReal reports whether every component of target below root is a real
// directory (root itself is trusted). A session writes the checkout; foremand
// must never act through a link it planted.
func walkReal(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return false
	}
	cur := root
	if rel == "." {
		return true
	}
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		cur = filepath.Join(cur, part)
		if !isRealDir(cur) {
			return false
		}
	}
	return true
}
