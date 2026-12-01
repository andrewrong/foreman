package launch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// A uv cache is written by every `uv sync` (markers, locks, the project's own
// editable build), so a Run needs a private one; copying all of it costs
// 20k files. The measured layout (D-178) lets a Run link what uv only reads:
//
//	archive-v0/<entry>                 one link per entry (unpacked wheels)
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
)

func uvCloned() []string {
	return []string{"wheels-v6", "simple-v25", "interpreter-v4", "builds-v0"}
}

// isUvCache reports whether src has the shape of a uv cache.
func isUvCache(src string) bool { return isDir(filepath.Join(src, uvLinked)) }

// uvFarm builds the private cache dst from the warm uv cache src.
func uvFarm(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if err := os.Mkdir(dst, 0o700); err != nil {
		return err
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
		case e.Name() == uvLinked:
			err = linkEntries(from, to)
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

// linkEntries makes dst a real directory holding one link per entry of src.
func linkEntries(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if err := os.Mkdir(dst, 0o700); err != nil {
		return err
	}
	for _, e := range entries {
		if err := os.Symlink(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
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
