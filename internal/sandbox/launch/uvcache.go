package launch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// A uv cache is written by every `uv sync` (markers, locks, the project's own
// editable build), so a Run needs a private one; copying all of it costs
// 20k files. The measured layout (D-178) lets a Run link what uv only reads:
//
//	archive-v0                         linked farm (checkout dies with the run dir):
//	                                   <hash>/<top> are real directories (uv looks
//	                                   for the .dist-info there and copy mode does
//	                                   not follow a linked directory), one link per
//	                                   entry below, installed with UV_LINK_MODE=symlink
//	                                   (copy and clone mode failed on this layout).
//	                                   Otherwise (a session checkout, whose .venv
//	                                   outlives the run dir) cloned, no marker.
//	sdists-v9/<index>/<pkg>/<ver>/<x>  one link per built-sdist directory; the
//	                                   files beside them (.lock, revision.*) are copies
//	sdists-v9/editable                 private, empty
//	wheels-v6, simple-v25, interpreter-v4, builds-v0, root files   cloned
//
// Any other bucket, a bucket of another version number or a file too big to
// copy makes uvFarm fail with errUvLayout, and the caller clones the whole cache.
var errUvLayout = errors.New("launch: unknown uv cache layout")

const (
	uvLinked    = "archive-v0"
	uvSdists    = "sdists-v9"
	uvEditable  = "editable"
	uvSdistDeep = 3 // sdists-v9/<index>/<pkg>/<ver>
	uvCopyMax   = 1 << 20
	// uvLinkDepth: archive-v0/<hash>/<top> are real directories.
	uvLinkDepth = 3
)

// uvLinkedMarker is the file that says the cache links into the warm version:
// uv must then install by symlink (uvLinkEnv), because copy mode does not follow
// a linked directory.
const (
	uvLinkedMarker = ".foreman-linked"
	uvLinkEnv      = "UV_LINK_MODE=symlink"
)

// uvLinkedFarm reports whether one of the language caches of pol is a linked farm.
func uvLinkedFarm(pol policy.Policy) bool {
	for _, name := range pol.LangCaches() {
		if _, err := os.Lstat(filepath.Join(pol.LangCache(name), uvLinkedMarker)); err == nil {
			return true
		}
	}
	return false
}

func uvCloned() []string {
	return []string{"wheels-v6", "simple-v25", "interpreter-v4", "builds-v0"}
}

// isUvCache reports whether src has the shape of a uv cache.
func isUvCache(src string) bool { return isDir(filepath.Join(src, uvLinked)) }

// uvFarm builds the private cache dst from the warm uv cache src.
// linked says whether archive-v0 is linked (marker, UV_LINK_MODE) or cloned.
func uvFarm(src, dst string, linked bool) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if err := os.Mkdir(dst, 0o700); err != nil {
		return err
	}
	if linked {
		if err := os.WriteFile(filepath.Join(dst, uvLinkedMarker), nil, 0o600); err != nil {
			return err
		}
	}
	cloned := map[string]bool{}
	for _, n := range uvCloned() {
		cloned[n] = true
	}
	for _, e := range entries {
		from, to := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		switch {
		case !e.IsDir():
			err = copyFile(from, to)
		case e.Name() == uvLinked && linked:
			err = linkEntries(from, to, uvLinkDepth)
		case e.Name() == uvLinked:
			err = CloneTree(from, to)
		case e.Name() == uvSdists:
			err = sdistsFarm(from, to, 0)
		case cloned[e.Name()]:
			err = CloneTree(from, to)
		default:
			err = fmt.Errorf("%w: bucket %s", errUvLayout, e.Name())
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// linkEntries mirrors src down to depth levels as real directories and links
// everything below.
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

// sdistsFarm mirrors sdists-v9 down to uvSdistDeep levels as real directories;
// below that every directory is linked.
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

// copyFile copies the small file src to dst; a big one means the layout is not
// the measured one.
func copyFile(src, dst string) error {
	fi, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: %s is not a regular file", errUvLayout, src)
	}
	if fi.Size() > uvCopyMax {
		return fmt.Errorf("%w: %s is %d bytes", errUvLayout, src, fi.Size())
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o600)
}
