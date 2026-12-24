package git

import (
	"context"
	"fmt"
	"path/filepath"
)

// PackCount is how many packs the object store of gitDir (a bare repo, or the
// .git directory) holds.
func PackCount(gitDir string) int {
	ps, _ := filepath.Glob(filepath.Join(gitDir, "objects", "pack", "*.pack"))
	return len(ps)
}

// RepackAbove consolidates the packs of the repo at dir (whose git directory is
// gitDir) into one when it holds more than limit of them; limit <= 0 never
// repacks (D-603). Fetches add a pack each and the runner turns auto gc off, so
// nothing else does it.
//
// -a -d -k -l: one pack replaces the old ones; unreachable objects are kept and
// objects borrowed through alternates are not copied. Other repos borrow this
// one's objects (clone --shared), so an object none of its refs reaches may be
// the one a borrower's ref points at: never prune, never repack without -k.
// The caller serializes it with the fetches of the same repo.
func (r *Runner) RepackAbove(ctx context.Context, dir, gitDir string, limit int) error {
	if limit <= 0 || PackCount(gitDir) <= limit {
		return nil
	}
	if _, err := r.Run(ctx, dir, "repack", "-a", "-d", "-k", "-l", "-q"); err != nil {
		return fmt.Errorf("git: repack %s: %w", filepath.Base(dir), err)
	}
	return nil
}
