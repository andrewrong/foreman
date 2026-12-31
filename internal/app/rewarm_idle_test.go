package app

import (
	"context"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
)

// D-315: an idle daemon whose mirror moved to a new default-branch head warms
// the cache for it (no progressed tick needed), so the health check, which
// waits for the warm-up of the head, becomes due; a head already failed is not
// warmed again.
func TestRewarmWhenMirrorHeadMovesWhileIdle(t *testing.T) {
	t.Parallel()
	ctx, r := context.Background(), newRemoteRig(t, nil)
	m := r.m
	var warmed []string
	p := &Project{ProjectID: "demo", Mirror: m, CacheDir: t.TempDir()}
	p.warmFn = func(_ context.Context, _ Config, sha string) (recover.Check, error) {
		warmed = append(warmed, sha)
		return recover.Check{Name: warmCheck, Detail: "fake failure"}, nil // a failed warm-up still ends the wait (D-088)
	}
	a := &App{Project: p, Projects: []*Project{p}}
	cfg := Config{Clock: r.clk}

	head, ready, err := p.readyHead(ctx)
	if err != nil || ready {
		t.Fatalf("before the warm-up: head %s ready=%v err=%v", head, ready, err)
	}
	a.rewarmIdle(ctx, cfg) // head A
	if len(warmed) != 1 || warmed[0] != head {
		t.Fatalf("warmed = %v, want [%s]", warmed, head)
	}

	b := r.push("owner push") // the background refresh moves the mirror to B; nothing progressed
	if err := m.Update(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ready, _ := p.readyHead(ctx); ready {
		t.Fatal("head B ready before it was warmed")
	}
	a.rewarmIdle(ctx, cfg)
	if len(warmed) != 2 || warmed[1] != b {
		t.Fatalf("warmed = %v, want B %s second", warmed, b)
	}
	if got, ready, _ := p.readyHead(ctx); got != b || !ready {
		t.Fatalf("after idle re-warm: head %s ready=%v, want %s ready", got, ready, b)
	}
	a.rewarmIdle(ctx, cfg) // nothing moved, B already failed: no repeat
	if len(warmed) != 2 {
		t.Fatalf("warmed again for the same head: %v", warmed)
	}
}
