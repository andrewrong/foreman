package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/workspace/git"
)

// remoteWork is a working clone of the remote that can push new commits.
func remoteWork(t *testing.T, r *git.Runner, remote string) string {
	t.Helper()
	ctx := context.Background()
	work := filepath.Join(t.TempDir(), "work")
	must(r.Run(ctx, "", "clone", "-q", "--", remote, work))
	return work
}

func pushCommit(t *testing.T, r *git.Runner, work, name string) string {
	t.Helper()
	ctx := context.Background()
	mustErr(t, os.WriteFile(filepath.Join(work, name), []byte(name), 0o600))
	must(r.Run(ctx, work, "add", "-A"))
	must(r.Run(ctx, work, "commit", "-q", "-m", name))
	must(r.Run(ctx, work, "push", "-q", "origin", "HEAD:refs/heads/main"))
	return must(r.Line(ctx, work, "rev-parse", "HEAD"))
}

func TestMirrorRefetchKeepsImportedBranch(t *testing.T) {
	ctx := context.Background()
	r := newRunner(t)
	remote := seedRemote(t, r)
	m, err := CloneMirror(ctx, r, filepath.Join(t.TempDir(), "repo.git"), remote)
	mustErr(t, err)
	fake := clock.NewFake(time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC))
	m.UseClock(fake)

	// A stage merged a step back into foremand's integration directory and
	// imported the requirement branch; the remote has not seen it yet.
	integ := filepath.Join(t.TempDir(), "integ")
	must(r.Run(ctx, "", "clone", "--no-checkout", "--", m.Dir, integ))
	must(r.Run(ctx, integ, "checkout", "-q", "-b", "foreman/r1", "origin/main"))
	mustErr(t, os.WriteFile(filepath.Join(integ, "b.txt"), []byte("step\n"), 0o600))
	must(r.Run(ctx, integ, "add", "-A"))
	must(r.Run(ctx, integ, "commit", "-q", "-m", "step 1"))
	tip := must(r.Line(ctx, integ, "rev-parse", "HEAD"))
	mustErr(t, m.ImportBranch(ctx, integ, "foreman/r1"))

	// The owner pushes main meanwhile: the idle refresh must bring it in
	// without deleting the imported branch.
	head := pushCommit(t, r, remoteWork(t, r, remote), "owner.txt")
	fake.Advance(11 * time.Minute)
	mustErr(t, m.Refetch(ctx))
	if got, err := m.BranchSHA(ctx, "main"); err != nil || got != head {
		t.Fatalf("main after Refetch = %q, %v; want %s", got, err, head)
	}
	if got, err := m.BranchSHA(ctx, "foreman/r1"); err != nil || got != tip {
		t.Fatalf("imported branch after Refetch = %q, %v; want %s", got, err, tip)
	}
	if got := m.LastUpdate(); !got.Equal(fake.Now()) {
		t.Fatalf("LastUpdate = %s, want %s", got, fake.Now())
	}

	// A stage's Update prunes it, as documented (the PR push publishes it).
	mustErr(t, m.Update(ctx))
	if _, err := m.BranchSHA(ctx, "foreman/r1"); err == nil {
		t.Fatal("Update kept an imported branch the remote does not have")
	}
}

// The remote already has an older foreman/r1 (an earlier PR push); a stage
// imported a newer one. The background fetch must not move it back.
func TestMirrorRefetchDoesNotMoveImportedBranchBack(t *testing.T) {
	ctx := context.Background()
	r := newRunner(t)
	remote := seedRemote(t, r)
	work := remoteWork(t, r, remote)
	mustErr(t, os.WriteFile(filepath.Join(work, "old.txt"), []byte("old\n"), 0o600))
	must(r.Run(ctx, work, "add", "-A"))
	must(r.Run(ctx, work, "commit", "-q", "-m", "old step"))
	old := must(r.Line(ctx, work, "rev-parse", "HEAD"))
	must(r.Run(ctx, work, "push", "-q", "origin", "HEAD:refs/heads/foreman/r1"))
	must(r.Run(ctx, work, "reset", "-q", "--hard", "origin/main"))

	m, err := CloneMirror(ctx, r, filepath.Join(t.TempDir(), "repo.git"), remote)
	mustErr(t, err)
	integ := filepath.Join(t.TempDir(), "integ")
	must(r.Run(ctx, "", "clone", "--no-checkout", "--", m.Dir, integ))
	must(r.Run(ctx, integ, "checkout", "-q", "-b", "foreman/r1", "origin/main"))
	mustErr(t, os.WriteFile(filepath.Join(integ, "new.txt"), []byte("new\n"), 0o600))
	must(r.Run(ctx, integ, "add", "-A"))
	must(r.Run(ctx, integ, "commit", "-q", "-m", "new step"))
	tip := must(r.Line(ctx, integ, "rev-parse", "HEAD"))
	mustErr(t, m.ImportBranch(ctx, integ, "foreman/r1"))
	if tip == old {
		t.Fatal("test setup: imported tip equals the remote's")
	}

	head := pushCommit(t, r, work, "owner.txt")
	mustErr(t, m.Refetch(ctx))
	if got, err := m.BranchSHA(ctx, "main"); err != nil || got != head {
		t.Fatalf("main after Refetch = %q, %v; want %s", got, err, head)
	}
	if got, err := m.BranchSHA(ctx, "foreman/r1"); err != nil || got != tip {
		t.Fatalf("imported branch after Refetch = %q, %v; want %s (remote has %s)", got, err, tip, old)
	}
}

func TestMirrorFetchesAreSerialised(t *testing.T) {
	ctx := context.Background()
	r := newRunner(t)
	remote := seedRemote(t, r)
	m, err := CloneMirror(ctx, r, filepath.Join(t.TempDir(), "repo.git"), remote)
	mustErr(t, err)
	work := remoteWork(t, r, remote)
	for i := 0; i < 3; i++ { // the remote moves, so every fetch has a ref to lock
		pushCommit(t, r, work, "f"+string(rune('a'+i)))
		var wg sync.WaitGroup
		errs := make(chan error, 6)
		for j := 0; j < 6; j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if j%2 == 0 {
					errs <- m.Update(ctx)
				} else {
					errs <- m.Refetch(ctx)
				}
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("concurrent fetch failed: %v", err)
			}
		}
	}
}

func TestMirrorUpdateWaitEndsWithContext(t *testing.T) {
	r := newRunner(t)
	m, err := CloneMirror(context.Background(), r, filepath.Join(t.TempDir(), "repo.git"), seedRemote(t, r))
	mustErr(t, err)
	mustErr(t, m.lock(context.Background())) // a background fetch holds the gate
	defer m.unlock()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := m.Update(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Update waiting on a busy mirror = %v, want context.Canceled", err)
	}
	if !m.LastUpdate().IsZero() {
		t.Fatal("a cancelled wait counted as an update")
	}
}
