package integrate

import (
	"context"
	"errors"
	"testing"
)

// D-126 1: a push runs the guard on the merge-base..tip range first, a refusal
// sends nothing, and a Dir without a guard pushes nothing at all.
func TestPushNeedsAGuardAndHonoursItsRefusal(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, "main")
	readyToPush(t, w)

	w.integ.UsePushGuard(nil)
	if err := w.integ.Push(ctx, "r1"); !errors.Is(err, ErrNoPushGuard) {
		t.Fatalf("without a guard: %v, want ErrNoPushGuard", err)
	}

	refuse := errors.New("guard says no")
	var base, head string
	w.integ.UsePushGuard(func(_ context.Context, dir, b, h string) error {
		if dir != w.integ.Path {
			t.Errorf("guard dir = %s, want the integration dir", dir)
		}
		base, head = b, h
		return refuse
	})
	if err := w.integ.Push(ctx, "r1"); !errors.Is(err, refuse) {
		t.Fatalf("with a refusing guard: %v", err)
	}
	if want := w.integLine("rev-parse", "refs/heads/foreman/r1"); head != want {
		t.Errorf("guard head = %s, want the branch tip %s", head, want)
	}
	if want := w.integLine("rev-parse", "refs/remotes/mirror/main"); base != want {
		t.Errorf("guard base = %s, want the default branch commit %s", base, want)
	}
	if _, err := w.r.Line(ctx, w.remote, "rev-parse", "--verify", "--quiet", "refs/heads/foreman/r1"); err == nil {
		t.Fatal("a refused push reached the remote")
	}
	for _, c := range w.rec.cmds {
		if sub := subcommand(c, w.r); len(sub) > 0 && sub[0] == "push" {
			t.Fatalf("a push command ran although every guard refused: %v", sub)
		}
	}
}
