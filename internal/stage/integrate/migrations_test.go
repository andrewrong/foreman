package integrate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// test:integrate-migration-number-collision (D-235): the requirement branch adds
// migrations/0002_a.sql, the default branch moved on with migrations/0002_b.sql.
// The merge of the default branch is clean, but the number is taken twice: the
// run is l1_fail naming both files and nothing is pushed. With another number
// or without pr.migration_dirs the branch goes out.
func TestIntegrateMigrationNumberCollision(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorldWith(t, map[string]string{"migrations/0002_a.sql": "a\n"})
	other := filepath.Join(t.TempDir(), "other")
	if _, err := w.git.Run(ctx, "", "clone", "--quiet", w.remote, other); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(other, "migrations"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "migrations", "0002_b.sql"), []byte("b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "main takes 0002"}, {"push", "-q", "origin", "HEAD:refs/heads/main"}} {
		if _, err := w.git.Run(ctx, other, args...); err != nil {
			t.Fatal(err)
		}
	}
	env := w.env
	env.Mirror = session.OpenMirror(w.git, session.MirrorDir(w.git.Home(), "p"))
	r := w.req(false, 0)
	r.SessionRepo, r.MigrationDirs = w.sess.Dir, []string{"migrations/"}

	res, err := Run(ctx, env, r)
	if err != nil || res.Event == nil || res.Event.Name != model.EventL1Fail || res.Pushed {
		t.Fatalf("result %+v, %v; want l1_fail and no push", res, err)
	}
	if got := res.Event.FailingTests; len(got) != 1 || got[0] != "migration-number-collision" {
		t.Errorf("failing tests %v", got)
	}
	tail := res.Event.LogTail
	for _, want := range []string{"migrations/0002_a.sql", "migrations/0002_b.sql", "git merge refs/foreman/default", "next free number"} {
		if !strings.Contains(tail, want) {
			t.Errorf("tail lacks %q:\n%s", want, tail)
		}
	}
	if out, _ := w.git.Line(ctx, w.remote, "rev-parse", "--verify", "--quiet", "refs/heads/foreman/r1"); out != "" {
		t.Errorf("the colliding branch was pushed: %s", out)
	}

	r.MigrationDirs = nil // not configured: not checked
	if res, err := Run(ctx, env, r); err != nil || res.Event != nil || !res.Pushed {
		t.Fatalf("unconfigured: %+v, %v; want a push", res, err)
	}
}

// A new migration with a free number next to the default branch's is no clash.
func TestIntegrateMigrationFreeNumberPasses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorldWith(t, map[string]string{"migrations/0003_a.sql": "a\n"})
	env := w.env
	env.Mirror = session.OpenMirror(w.git, session.MirrorDir(w.git.Home(), "p"))
	r := w.req(false, 0)
	r.SessionRepo, r.MigrationDirs = w.sess.Dir, []string{"migrations/"}
	if res, err := Run(ctx, env, r); err != nil || res.Event != nil || !res.Pushed {
		t.Fatalf("%+v, %v; want a push", res, err)
	}
}
