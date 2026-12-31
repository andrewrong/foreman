package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
)

// D-484: the rehearsal warms the project cache first. A head whose warm-up
// failed before (a tool the toolchain file declares was not installed yet) is
// tried again, and a warm-up that still fails stops the rehearsal with its
// reason instead of letting L0 fail on an empty cache.
func TestRehearsalWarmRetriesFailedHead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	m := newRemoteRig(t, nil).m // one commit on main
	head, err := m.BranchSHA(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	var fail bool
	p := &Project{ProjectID: "demo", Mirror: m, CacheDir: t.TempDir()}
	p.warmFn = func(_ context.Context, _ Config, sha string) (recover.Check, error) {
		calls++
		if sha != head {
			t.Errorf("warmed %s, want %s", sha, head)
		}
		if fail {
			return recover.Check{Name: warmCheck, Detail: "toolchain: node@20 is declared in mise.toml but not installed"}, nil
		}
		return recover.Check{Name: warmCheck, OK: true, Detail: "warmed"}, nil
	}
	p.warmFailed.Store(head) // the daemon's start-up warm-up failed for this head

	cfg := Config{Clock: clock.NewFake(time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC))}
	if err := p.warmForRehearsal(ctx, cfg); err != nil || calls != 1 {
		t.Fatalf("failed head must be retried: calls=%d err=%v", calls, err)
	}
	fail = true
	err = p.warmForRehearsal(ctx, cfg)
	if err == nil || !strings.Contains(err.Error(), "node@20 is declared in mise.toml but not installed") {
		t.Fatalf("a warm-up that fails again must stop the rehearsal with its reason, got %v", err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
}
