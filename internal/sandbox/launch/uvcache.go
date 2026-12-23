package launch

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// A uv cache is written by every `uv sync` (markers, locks, the project's own
// editable build), so a Run needs a private one; the measured layout (D-178)
// lets it link what uv only reads. A bucket is handled by its family, whatever
// its version suffix (a newer uv renames them: sdists-v11 ...; D-581):
//
//	archive-vN   linked farm: <hash>/<top> are real directories (uv looks for the
//	             .dist-info there and copy mode does not follow a linked directory),
//	             one link per entry below, installed with UV_LINK_MODE=symlink
//	             (copy and clone mode failed on this layout). Otherwise (a session
//	             checkout, whose .venv outlives the run dir) cloned, no marker.
//	files-vN     content-addressed (<xx>/<sha256>), never rewritten: <xx> are real
//	             directories, one link per file below
//	sdists-vN/<index>/<pkg>/<ver>/<x>  one link per built-sdist directory; the
//	             files beside them (.lock, revision.*) are copies
//	sdists-vN/editable                 private, empty
//	wheels, simple, interpreter, builds, root files   cloned
//
// Any other bucket (environments-v2, git-v0 ...) is cloned on its own, any file
// beside them copied (on a RAM disk a copy of the bulk costs gigabytes per check).
// A non-regular entry makes uvFarm fail with errUvLayout: the caller clones all.
var errUvLayout = errors.New("launch: unknown uv cache layout")

const (
	uvLinked    = "archive-v0"
	uvEditable  = "editable"
	uvSdistDeep = 3 // sdists-vN/<index>/<pkg>/<ver>
)

// uvLinkedMarker: the cache links into the warm version, uv must install by symlink.
const (
	uvLinkedMarker = ".foreman-linked"
	uvLinkEnv      = "UV_LINK_MODE=symlink"
)

func uvLinkedFarm(pol policy.Policy) bool {
	for _, name := range pol.LangCaches() {
		if _, err := os.Lstat(filepath.Join(pol.LangCache(name), uvLinkedMarker)); err == nil {
			return true
		}
	}
	return false
}

// uvFamily: "sdists-v11" is "sdists".
func uvFamily(name string) string {
	if b := strings.TrimRight(name, "0123456789"); b != name && strings.HasSuffix(b, "-v") {
		return strings.TrimSuffix(b, "-v")
	}
	return name
}

// uvLinkDepth: levels of a linked family kept as real directories (0: not linked).
func uvLinkDepth(fam string) int { return map[string]int{"archive": 3, "files": 2}[fam] }

// isUvCache reports whether src has the shape of a uv cache.
func isUvCache(src string) bool { return isDir(filepath.Join(src, uvLinked)) }

// uvFarm builds the private cache dst from the warm uv cache src; archive-v0 is
// linked (marker, UV_LINK_MODE) when linked, else cloned.
func uvFarm(src, dst string, linked bool) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if err := os.Mkdir(dst, 0o700); err != nil {
		return err
	}
	if linked {
		if err = os.WriteFile(filepath.Join(dst, uvLinkedMarker), nil, 0o600); err != nil {
			return err
		}
	}
	for _, e := range entries {
		from, to := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		fam := uvFamily(e.Name())
		depth := uvLinkDepth(fam)
		switch {
		case !e.IsDir():
			err = copyFile(from, to)
		case depth > 0 && linked:
			err = linkEntries(from, to, depth)
		case depth > 0 || slices.Contains([]string{"wheels", "simple", "interpreter", "builds"}, fam):
			err = CloneTree(from, to)
		case fam == "sdists":
			err = sdistsFarm(from, to, 0)
		default:
			slog.Info("uv cache bucket not known to the farm: cloned on its own", "bucket", e.Name())
			err = CloneTree(from, to)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// linkEntries mirrors src to depth levels as real directories, links the rest.
func linkEntries(src, dst string, depth int) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if err := os.Mkdir(dst, 0o700); err != nil {
		return err
	}
	for _, e := range entries {
		from, to := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		if depth > 1 && e.IsDir() {
			err = linkEntries(from, to, depth-1)
		} else {
			err = os.Symlink(from, to)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// sdistsFarm mirrors sdists-vN to uvSdistDeep levels, links the directories below.
func sdistsFarm(src, dst string, depth int) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if err := os.Mkdir(dst, 0o700); err != nil {
		return err
	}
	for _, e := range entries {
		from, to := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		switch {
		case !e.IsDir():
			err = copyFile(from, to)
		case depth == 0 && e.Name() == uvEditable:
			err = os.Mkdir(to, 0o700)
		case depth >= uvSdistDeep:
			err = os.Symlink(from, to)
		default:
			err = sdistsFarm(from, to, depth+1)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// copyFile copies the regular file src to dst; anything else is an unknown layout.
func copyFile(src, dst string) error {
	fi, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: %s is not a regular file", errUvLayout, src)
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o600)
}
