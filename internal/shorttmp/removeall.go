package shorttmp

import (
	"os"
	"path/filepath"
)

// RemoveAll is os.RemoveAll that does not give up on a tree that is read-only:
// a Go module cache (files 0444, directories 0555) cannot be removed as it is.
// When the first attempt fails it restores owner access on every directory
// below path (links are not followed) and tries again, and it returns the error
// of that second attempt: a tree that stays is reported, never dropped (D-601).
// A missing path is not an error.
func RemoveAll(path string) error {
	if err := os.RemoveAll(path); err == nil {
		return nil
	}
	_ = filepath.WalkDir(path, func(q string, d os.DirEntry, _ error) error {
		if d != nil && d.IsDir() {
			_ = os.Chmod(q, 0o700)
		}
		return nil
	})
	return os.RemoveAll(path)
}
