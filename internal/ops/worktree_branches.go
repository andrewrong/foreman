package ops

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// sweepBranches deletes the worktree-agent-* and task/* branches that are fully
// merged into the target (D-670) and lists those that are not. A branch a
// worktree has checked out stays. So does one whose reflog moved after cutoff:
// a branch just cut from the target looks merged though work is about to start
// on it; one without a reflog cannot be dated and stays too.
func sweepBranches(ctx context.Context, o SweepOptions, main string, cutoff time.Time, removable map[string]bool, out io.Writer) error {
	target := sweepTarget(ctx, main, o.Target)
	raw, err := Git(ctx, main, nil, "for-each-ref", "--format=%(refname:short)%09%(worktreepath)", "refs/heads/worktree-agent-*", "refs/heads/task")
	if err != nil {
		return err
	}
	for _, l := range strings.Split(raw, "\n") {
		branch, held, ok := strings.Cut(l, "\t")
		if !ok || (held != "" && !removable[held]) {
			continue
		}
		if _, err := Git(ctx, main, nil, "merge-base", "--is-ancestor", "refs/heads/"+branch, target); err != nil {
			fmt.Fprintf(out, "keep branch %s (not merged into %s)\n", branch, target)
			continue
		}
		if moved, ok := branchMoved(ctx, main, branch); !ok || moved.After(cutoff) {
			fmt.Fprintf(out, "keep branch %s (merged, but new or without a reflog)\n", branch)
			continue
		}
		if !o.Apply {
			fmt.Fprintf(out, "would delete branch %s (merged into %s)\n", branch, target)
			continue
		}
		// -D: merged was just shown against the target, which -d does not look at.
		if _, err := Git(ctx, main, nil, "branch", "-D", branch); err != nil {
			fmt.Fprintf(out, "keep branch %s (error: %v)\n", branch, err)
			continue
		}
		fmt.Fprintf(out, "deleted branch %s\n", branch)
	}
	return nil
}

// sweepTarget is want when it names a commit, else the main worktree's
// upstream, else its HEAD.
func sweepTarget(ctx context.Context, main, want string) string {
	for _, t := range []string{want, "@{upstream}"} {
		if t == "" {
			continue
		}
		name, err := Git(ctx, main, nil, "rev-parse", "--abbrev-ref", "--verify", "--quiet", t)
		if err == nil && strings.TrimSpace(name) != "" {
			return strings.TrimSpace(name)
		}
	}
	return "HEAD"
}

// branchMoved is when the branch last moved, from its reflog.
func branchMoved(ctx context.Context, main, branch string) (time.Time, bool) {
	// With --date=unix the entry's selector reads <ref>@{<seconds>}.
	raw, err := Git(ctx, main, nil, "log", "-g", "-n", "1", "--date=unix", "--format=%gd", "refs/heads/"+branch, "--")
	_, at, ok := strings.Cut(strings.TrimSpace(raw), "@{")
	sec, perr := strconv.ParseInt(strings.TrimSuffix(at, "}"), 10, 64)
	if err != nil || !ok || perr != nil {
		return time.Time{}, false
	}
	return time.Unix(sec, 0), true
}
