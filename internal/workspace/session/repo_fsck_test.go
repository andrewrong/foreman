package session

import (
	"context"
	"path/filepath"
	"testing"
)

// TestSessionRepoFsckClean: a freshly created session repo has no dangling
// remote-tracking leftovers (refs/remotes/origin/HEAD pointed at a deleted ref
// and made fsck exit 2).
func TestSessionRepoFsckClean(t *testing.T) {
	ctx := context.Background()
	r := newRunner(t)
	remote := seedRemote(t, r)
	m, err := CloneMirror(ctx, r, filepath.Join(t.TempDir(), "repo.git"), remote)
	mustErr(t, err)
	repo, err := Create(ctx, r, m, filepath.Join(t.TempDir(), "sess"), Spec{ReqID: "r1", BaseBranch: "main", Identity: sessionIdent()})
	mustErr(t, err)
	if out, err := r.Run(ctx, repo.Dir, "fsck", "--full", "--no-dangling"); err != nil {
		t.Fatalf("fsck: %v\n%s", err, out)
	}
	if out := must(r.Run(ctx, repo.Dir, "for-each-ref", "refs/remotes")); out != "" {
		t.Fatalf("remote-tracking refs left: %q", out)
	}
}
