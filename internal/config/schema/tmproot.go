package schema

import (
	"path/filepath"

	"github.com/andrewrong/foreman/internal/shorttmp"
)

// tmpRootLen checks tmp_root against shorttmp.MaxRootLen on the path after
// symlinks, which is the one srt and the unix socket see; a root that does not
// exist yet is judged by its raw path (the launcher refuses it later anyway).
func (c *checker) tmpRootLen(root string) {
	if root == "" {
		return
	}
	resolved := root
	if real, err := filepath.EvalSymlinks(root); err == nil {
		resolved = real
	}
	if len(resolved) > shorttmp.MaxRootLen {
		c.bad("tmp_root", "%s is %d bytes after resolving symlinks, limit %d (<tmp_root>/fm-<run id>-<tag> must fit in %d bytes for the unix socket path)", resolved, len(resolved), shorttmp.MaxRootLen, shorttmp.MaxLen)
	}
}
