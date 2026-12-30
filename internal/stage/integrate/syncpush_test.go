package integrate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// outsideCommit puts one commit on the remote branch foreman/r1 the way a person
// would from another checkout: on top of base (a remote ref or sha to fetch).
func (w *world) outsideCommit(base string) string {
	w.t.Helper()
	ctx := context.Background()
	dir, err := os.MkdirTemp(w.root, "outside")
	if err != nil {
		w.t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-b", "x"}, {"fetch", w.remote, base}, {"checkout", "-q", "FETCH_HEAD"}} {
		if _, err := w.git.Run(ctx, dir, args...); err != nil {
			w.t.Fatalf("git %v: %v", args, err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "outside.txt"), []byte("by a person\n"), 0o600); err != nil {
		w.t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "outside"}, {"push", w.remote, "HEAD:refs/heads/foreman/r1"}} {
		if _, err := w.git.Run(ctx, dir, args...); err != nil {
			w.t.Fatalf("git %v: %v", args, err)
		}
	}
	sha, err := w.git.Line(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		w.t.Fatal(err)
	}
	return sha
}

// test:push-non-fast-forward-syncs-or-holds (D-151): a push the remote refuses
// because the branch moved. When the remote tip is a descendant of the local
// tip, foreman fetches, fast-forwards and continues from that head; when the
// two diverged it stops with a needs-action error and never force-pushes.
func TestPushNonFastForwardSyncsOrHolds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("remote is a descendant: fast-forward and continue", func(t *testing.T) {
		w := newWorld(t)
		if res, err := Run(ctx, w.env, w.req(false, 0)); err != nil || res.PR != 7 {
			t.Fatalf("first run: %+v %v", res, err)
		}
		ahead := w.outsideCommit("refs/heads/foreman/r1") // the branch moved on the remote
		res, err := Run(ctx, w.env, w.req(false, 7))
		if err != nil {
			t.Fatalf("the refused push was not settled: %v", err)
		}
		if res.Head != ahead {
			t.Fatalf("continued from %s, want the remote tip %s", res.Head, ahead)
		}
		if local, err := w.integ.BranchSHA(ctx, "r1"); err != nil || local != ahead {
			t.Fatalf("local branch = %s %v, want fast-forwarded to %s", local, err, ahead)
		}
		if got, _ := w.git.Line(ctx, w.remote, "rev-parse", "refs/heads/foreman/r1"); got != ahead {
			t.Fatalf("remote branch = %s, want it untouched at %s", got, ahead)
		}
	})
	t.Run("diverged: hold and never force", func(t *testing.T) {
		w := newWorld(t)
		other := w.outsideCommit("refs/heads/main") // a history foreman does not have
		_, err := Run(ctx, w.env, w.req(false, 0))
		reason, ok := model.ActionReason(err)
		if !ok || !strings.Contains(reason, "foreman 之外被改动") {
			t.Fatalf("error = %v, want needs-action naming the outside change", err)
		}
		if got, _ := w.git.Line(ctx, w.remote, "rev-parse", "refs/heads/foreman/r1"); got != other {
			t.Fatalf("remote branch = %s, want it left at %s (no force push)", got, other)
		}
	})
}
