package session

import (
	"context"
	"path/filepath"
	"testing"
)

// RemoteHead asks the remote itself, not the mirror's refs: the branch tip a
// push moved after the mirror last fetched is what it returns (D-318).
func TestMirrorRemoteHead(t *testing.T) {
	ctx := context.Background()
	r := newRunner(t)
	remote := seedRemote(t, r)
	m, err := CloneMirror(ctx, r, filepath.Join(t.TempDir(), "repo.git"), remote)
	mustErr(t, err)

	head := pushCommit(t, r, remoteWork(t, r, remote), "owner.txt") // the mirror has not fetched it
	got, err := m.RemoteHead(ctx, "main")
	if err != nil || got != head {
		t.Fatalf("RemoteHead(main) = %q, %v; want %s", got, err, head)
	}
	if _, err := m.RemoteHead(ctx, "foreman/none"); err == nil {
		t.Fatal("RemoteHead of a branch the remote lacks returned no error")
	}
}
