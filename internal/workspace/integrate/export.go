package integrate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var shaRE = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// ExportCheckout creates a throwaway checkout of commit headSHA at dst for a
// sandboxed process that must be able to write its working tree and .git
// (L0). dst must not exist and must lie outside the integration directory.
//
// The checkout is a hardened "clone --local --no-hardlinks --no-checkout" of
// the integration directory (cwd outside dst) followed by a hardened
// "checkout --detach"; both run before any sandbox starts. The integration
// directory's own objects are copied (not linked: the sandbox may write dst,
// never the integration directory), and its alternates file, which names the
// mirror's objects, is copied with them. So the checkout reads everything
// through its own objects and the mirror's objects, the only object store the
// sandbox may read (access.yaml R0); the integration directory stays
// unreadable and denyWrite (D-045, D-056).
// foremand must not run git inside dst once the sandboxed process has been
// given the directory: its .git/config is then untrusted.
func (d *Dir) ExportCheckout(ctx context.Context, headSHA, dst string) error {
	if !shaRE.MatchString(headSHA) {
		return fmt.Errorf("integrate: export: not a commit sha: %q", headSHA)
	}
	if !filepath.IsAbs(dst) || filepath.Clean(dst) != dst {
		return fmt.Errorf("integrate: export: dst must be a clean absolute path: %q", dst)
	}
	if dst == d.Path || strings.HasPrefix(dst, d.Path+string(filepath.Separator)) {
		return fmt.Errorf("integrate: export: dst is inside the integration directory")
	}
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("integrate: export: dst exists: %s", dst)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	if _, err := d.r.Run(ctx, "", "clone", "--local", "--no-hardlinks", "--no-checkout", "--quiet", "--", d.Path, dst); err != nil {
		return err
	}
	// D-538: the checkout has no local base branch (the clone is detached and the
	// integration directory may sit on a requirement branch), so a command that
	// diffs against the base by name would die with "bad revision". Point it at
	// the fork point: such a diff then shows only the requirement's own changes.
	// --git-dir with a cwd outside dst, as the session repo does, and before the
	// detach: the only git command run inside dst stays the last one.
	fork, err := d.MergeBase(ctx, headSHA)
	if err != nil {
		return fmt.Errorf("integrate: export: fork point of %s: %w", d.Default, err)
	}
	if _, err := d.r.Run(ctx, "", "--git-dir", filepath.Join(dst, ".git"), "update-ref", "refs/heads/"+d.Default, fork); err != nil {
		return err
	}
	_, err = d.r.Run(ctx, dst, "checkout", "--quiet", "--detach", headSHA)
	return err
}

// ExportWithBase is ExportCheckout plus the default branch as the PR's base
// sees it: dst gets refs/remotes/origin/<default> and the local branch
// <default> at the mirror's tip, so a command that compares the head with the
// base (a CI-like script) works there. Like the export itself it runs git in
// dst, so it must finish before any process is given the directory.
func (d *Dir) ExportWithBase(ctx context.Context, headSHA, dst string) error {
	if err := d.ExportCheckout(ctx, headSHA, dst); err != nil {
		return err
	}
	remote := "refs/remotes/origin/" + d.Default
	if _, err := d.r.Run(ctx, dst, "fetch", "--quiet", "--no-tags", "--", d.Path, "+"+d.mirrorBase()+":"+remote); err != nil {
		return fmt.Errorf("integrate: export: base %s: %w", d.Default, err)
	}
	_, err := d.r.Run(ctx, dst, "update-ref", "refs/heads/"+d.Default, remote)
	return err
}
