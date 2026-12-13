package session

import (
	"context"
	"path/filepath"
	"testing"
)

// test:mirror-contains (D-416): ancestry in the mirror says whether a deployed
// commit carries a merge; a commit the mirror lacks is "not yet", not an error.
func TestMirrorContains(t *testing.T) {
	ctx := context.Background()
	r := newRunner(t)
	remote := seedRemote(t, r)
	m, err := CloneMirror(ctx, r, filepath.Join(t.TempDir(), "repo.git"), remote)
	mustErr(t, err)
	base, err := m.BranchSHA(ctx, "main")
	mustErr(t, err)
	next := pushCommit(t, r, remoteWork(t, r, remote), "later.txt")
	mustErr(t, m.Update(ctx))

	for _, c := range []struct {
		name, merge, deployed string
		want                  bool
	}{
		{"deployed is the merge", base, base, true},
		{"deployed is after the merge", base, next, true},
		{"deployed is before the merge", next, base, false},
		{"deployed commit unknown to the mirror", base, "0123456789012345678901234567890123456789", false},
	} {
		got, err := m.Contains(ctx, c.merge, c.deployed)
		if err != nil || got != c.want {
			t.Errorf("%s: Contains = %v, %v; want %v", c.name, got, err, c.want)
		}
	}
}
