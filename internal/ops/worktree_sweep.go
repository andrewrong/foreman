package ops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// DefaultSweepUnder is where Claude Code agents keep their worktrees.
const DefaultSweepUnder = ".claude/worktrees"

// sweepDirtyIdle is how long a worktree with uncommitted changes must be idle
// before it is removed: a paused worker cannot resume without its directory
// (D-734).
const sweepDirtyIdle = 72 * time.Hour

// SweepOptions configure SweepWorktrees (D-450).
type SweepOptions struct {
	Repo      string        // any directory of the repository
	Under     string        // subdirectory (of the main worktree) whose worktrees are candidates
	Leftovers string        // where patches of dirty worktrees go; default <main>/.local/worktree-leftovers
	Idle      time.Duration // a worktree with a file modified more recently than this is live
	Apply     bool          // false: only report
	// Target is what a branch must be merged into to be deleted (D-670); empty
	// or unknown: the upstream of the main worktree's branch, else its HEAD.
	Target string
	Clk    clock.Clock
}

type sweepWorktree struct {
	path   string
	locked bool
}

// SweepWorktrees removes the stale checkouts of the repository's worktrees
// under o.Under (D-450) and prints one line per candidate. Liveness is the lock
// and file mtimes only: HEAD or merged state says nothing about a live agent.
// A dirty checkout is kept for sweepDirtyIdle (D-734); changes in a removed one
// are first saved as a patch. Afterwards merged
// agent and task branches no worktree holds are deleted (sweepBranches).
func SweepWorktrees(ctx context.Context, o SweepOptions, out io.Writer) error {
	main, list, err := listWorktrees(ctx, o.Repo)
	if err != nil {
		return err
	}
	under := o.Under
	if under == "" {
		under = DefaultSweepUnder
	}
	if !filepath.IsAbs(under) {
		under = filepath.Join(main, under)
	}
	if r, err := filepath.EvalSymlinks(under); err == nil {
		under = r
	}
	leftovers := o.Leftovers
	if leftovers == "" {
		leftovers = filepath.Join(main, ".local", "worktree-leftovers")
	}
	cutoff := o.Clk.Now().Add(-o.Idle)
	removable := map[string]bool{} // what a dry run would remove: its branch is free afterwards
	for _, w := range list {
		if w.path == main || !strings.HasPrefix(w.path, under+string(filepath.Separator)) {
			continue
		}
		if err := sweepOne(ctx, o, main, leftovers, cutoff, w, out, removable); err != nil {
			fmt.Fprintf(out, "keep %s (error: %v)\n", w.path, err)
		}
	}
	if o.Apply {
		if _, err := Git(ctx, main, nil, "worktree", "prune"); err != nil {
			return err
		}
	}
	return sweepBranches(ctx, o, main, cutoff, removable, out)
}

func sweepOne(ctx context.Context, o SweepOptions, main, leftovers string, cutoff time.Time, w sweepWorktree, out io.Writer, removable map[string]bool) error {
	if w.locked {
		fmt.Fprintf(out, "keep %s (locked)\n", w.path)
		return nil
	}
	if _, err := os.Stat(w.path); err != nil {
		fmt.Fprintf(out, "keep %s (directory missing; prune handles it)\n", w.path)
		return nil
	}
	if modifiedSince(w.path, cutoff) {
		fmt.Fprintf(out, "keep %s (modified within %s)\n", w.path, o.Idle)
		return nil
	}
	status, err := Git(ctx, w.path, nil, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return err
	}
	dirty := strings.TrimSpace(status) != ""
	if keep := max(o.Idle, sweepDirtyIdle); dirty && modifiedSince(w.path, o.Clk.Now().Add(-keep)) {
		fmt.Fprintf(out, "keep %s (dirty, modified within %s)\n", w.path, keep)
		return nil
	}
	if !o.Apply {
		removable[w.path] = true
		fmt.Fprintf(out, "would remove %s (%s)\n", w.path, map[bool]string{true: "dirty", false: "clean"}[dirty])
		return nil
	}
	note := "clean"
	if dirty {
		patch, err := savePatch(ctx, o, w.path, leftovers)
		if err != nil {
			return fmt.Errorf("saving changes: %w", err)
		}
		note = "dirty, saved " + patch
	}
	if _, err := Git(ctx, main, nil, "worktree", "remove", "--force", w.path); err != nil {
		return err
	}
	fmt.Fprintf(out, "removed %s (%s)\n", w.path, note)
	return nil
}

var errFresh = errors.New("fresh")

// modifiedSince reports whether anything under dir (itself included) has an
// mtime after cutoff, stopping at the first hit.
func modifiedSince(dir string, cutoff time.Time) bool {
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // vanished while walking: not evidence of anything
		}
		if info, err := d.Info(); err == nil && info.ModTime().After(cutoff) {
			return errFresh
		}
		return nil
	})
	return errors.Is(err, errFresh)
}

// savePatch writes status, diff against HEAD and the untracked files (as
// new-file diffs) of the worktree to a file in leftovers.
func savePatch(ctx context.Context, o SweepOptions, dir, leftovers string) (string, error) {
	var b strings.Builder
	status, err := Git(ctx, dir, nil, "status", "--short", "--untracked-files=all")
	if err != nil {
		return "", err
	}
	b.WriteString("# git status --short\n")
	for _, l := range strings.Split(strings.TrimRight(status, "\n"), "\n") {
		b.WriteString("# " + l + "\n")
	}
	diff, err := Git(ctx, dir, nil, "diff", "HEAD", "--binary")
	if err != nil {
		return "", err
	}
	b.WriteString(diff)
	untracked, err := Git(ctx, dir, nil, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return "", err
	}
	for _, f := range strings.Split(untracked, "\x00") {
		if f == "" {
			continue
		}
		// --no-index exits 1 when the files differ; the diff is still on stdout.
		d, err := Git(ctx, dir, nil, "diff", "--no-index", "--binary", "--", os.DevNull, f)
		if d == "" && err != nil {
			return "", err
		}
		b.WriteString(d)
	}
	if err := os.MkdirAll(leftovers, 0o700); err != nil {
		return "", err
	}
	name := fmt.Sprintf("%s-%s.patch", filepath.Base(dir), o.Clk.Now().UTC().Format("20060102T150405Z"))
	path := filepath.Join(leftovers, name)
	return path, os.WriteFile(path, []byte(b.String()), 0o600)
}

// listWorktrees returns the main worktree path and every worktree of the
// repository containing dir.
func listWorktrees(ctx context.Context, dir string) (string, []sweepWorktree, error) {
	raw, err := Git(ctx, dir, nil, "worktree", "list", "--porcelain")
	if err != nil {
		return "", nil, err
	}
	var list []sweepWorktree
	for _, block := range strings.Split(raw, "\n\n") {
		var w sweepWorktree
		for _, l := range strings.Split(block, "\n") {
			switch {
			case strings.HasPrefix(l, "worktree "):
				w.path = strings.TrimPrefix(l, "worktree ")
			case l == "locked" || strings.HasPrefix(l, "locked "):
				w.locked = true
			}
		}
		if w.path != "" {
			list = append(list, w)
		}
	}
	if len(list) == 0 {
		return "", nil, fmt.Errorf("no worktrees listed for %s", dir)
	}
	return list[0].path, list, nil // the main worktree comes first
}
