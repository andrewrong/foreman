package nodemods

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Marker is the file that says a node_modules directory of a checkout was made
// by foreman: its top-level entries are symlinks into the warm cache. A real
// node_modules without it is never touched.
const Marker = ".foreman-linked"

// neverLinked are directories tools write their caches into: they are created
// fresh, inside the Run's own node_modules directory.
func neverLinked() []string { return []string{".cache", ".vite", ".vite-temp", ".vitest"} }

// Sync makes the checkout agree with the units of version dir ver, whose
// parent is the cache master (every link of ours points below it).
// For every language root whose unit was installed from exactly the inputs the
// checkout has, the unit is linked at all its positions, whole or not at all;
// when the inputs differ the links foreman made are dropped, so the ordinary
// install can run. It returns the roots that are linked. It never fails: any
// problem leaves the root unlinked, and it never writes through a link: the
// checkout is written by sessions, this runs outside the sandbox.
func Sync(ver, checkout string) map[string]bool {
	master := filepath.Dir(ver)
	rec, _ := LoadRecord(ver)
	linked := map[string]bool{}
	for root, u := range rec {
		if u.Kind == KindNpm {
			continue // cloned by CloneNpm, never linked (D-554)
		}
		if !unitValid(ver, u) {
			// Not stored in this version (its capture failed, or the unit is
			// gone): links of ours an older version left in a checkout that
			// outlives it would dangle, so they are dropped.
			if validRel(u.Base) && !slices.ContainsFunc(u.Members, func(m string) bool { return !validRel(m) }) {
				drop(master, checkout, u)
			}
			continue
		}
		if sum, _, ok := HashInputs(checkout, u.Files); !ok || sum != u.Hash {
			drop(master, checkout, u)
			continue
		}
		if link(master, ver, checkout, u) {
			linked[path.Clean(filepath.ToSlash(root))] = true
		} else {
			drop(master, checkout, u)
		}
	}
	return linked
}

// positions returns the node_modules directories of u in checkout.
func positions(checkout string, u Unit) []string {
	var out []string
	for _, m := range u.Members {
		out = append(out, filepath.Join(checkout, filepath.FromSlash(u.Base), filepath.FromSlash(m), "node_modules"))
	}
	return out
}

func link(master, ver, checkout string, u Unit) bool {
	pos := positions(checkout, u)
	for _, nm := range pos { // check every position before changing any
		if !walkReal(checkout, filepath.Dir(nm)) {
			return false
		}
		fi, err := os.Lstat(nm)
		switch {
		case os.IsNotExist(err):
		case err != nil || !fi.IsDir():
			return false
		case !hasMarker(nm):
			if es, err := os.ReadDir(nm); err != nil || len(es) > 0 {
				return false // a real node_modules is not ours
			}
		}
	}
	for i, nm := range pos {
		if !linkDir(master, filepath.Join(ver, StoreDir, u.Dir, filepath.FromSlash(u.Members[i]), "node_modules"), nm, u.Dir) {
			return false
		}
	}
	return true
}

func hasMarker(nm string) bool {
	fi, err := os.Lstat(filepath.Join(nm, Marker))
	return err == nil && fi.Mode().IsRegular()
}

// linkDir links every top-level entry of the stored tree src into nm and
// removes links of ours that no longer belong there.
func linkDir(master, src, nm, unit string) bool {
	if err := os.Mkdir(nm, 0o755); err != nil && !os.IsExist(err) {
		return false
	}
	if !hasMarker(nm) {
		if err := os.WriteFile(filepath.Join(nm, Marker), []byte(unit+"\n"), 0o644); err != nil {
			return false
		}
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return false
	}
	want := map[string]string{}
	for _, e := range entries {
		if n := e.Name(); n != Marker && !slices.Contains(neverLinked(), n) {
			want[n] = filepath.Join(src, n)
		}
	}
	have, _ := os.ReadDir(nm)
	for _, e := range have {
		n := e.Name()
		if n == Marker {
			continue
		}
		if t, ours := ourLink(master, filepath.Join(nm, n)); ours && want[n] != t {
			if os.Remove(filepath.Join(nm, n)) != nil {
				return false
			}
		}
	}
	for n, target := range want {
		p := filepath.Join(nm, n)
		if t, ours := ourLink(master, p); ours && t == target {
			continue
		}
		if !clearForeignLink(p) {
			return false
		}
		if err := os.Symlink(target, p); err != nil {
			return false
		}
	}
	return true
}

// clearForeignLink removes p when it is a symlink of someone else's (D-563: the
// relative links a pnpm left when it ran here before the unit had this
// member). A real file or directory is kept, so the link then fails on it.
func clearForeignLink(p string) bool {
	fi, err := os.Lstat(p)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return true
	}
	return os.Remove(p) == nil
}

// ourLink reports where p points when it is a symlink into the cache master.
func ourLink(master, p string) (target string, ours bool) {
	fi, err := os.Lstat(p)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return "", false
	}
	t, err := os.Readlink(p)
	return t, err == nil && strings.HasPrefix(t, master+string(filepath.Separator))
}

// drop removes the links foreman made at the positions of u, the marker, and
// the directories when nothing else is left in them.
func drop(master, checkout string, u Unit) {
	for _, nm := range positions(checkout, u) {
		if !walkReal(checkout, filepath.Dir(nm)) || !isRealDir(nm) || !hasMarker(nm) {
			continue
		}
		es, err := os.ReadDir(nm)
		if err != nil {
			continue
		}
		left := 0
		for _, e := range es {
			if e.Name() == Marker {
				continue
			}
			if _, ours := ourLink(master, filepath.Join(nm, e.Name())); ours {
				_ = os.Remove(filepath.Join(nm, e.Name()))
			} else {
				left++
			}
		}
		if left == 0 {
			_ = os.Remove(filepath.Join(nm, Marker))
			_ = os.Remove(nm)
		}
	}
}
