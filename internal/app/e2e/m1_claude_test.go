package e2e

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/clock"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

// The claude adapter uses bypassPermissions (D-056) and may only run inside
// srt. Composed without an srt path, the first dispatch (the author's
// test plan) is refused before any process exists and the machine stays where it
// was, to try again once srt is configured.
func TestClaudeHarnessWithoutSrtIsRefused(t *testing.T) {
	t.Parallel()
	f := NewFixture(t)
	ctx := context.Background()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(string) string { return "" })
	cfg := f.Config(clk, ghURL, nil)
	cfg.Harness, cfg.SrtPath = "claude", ""
	app, err := app.Compose(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	Seed(t, app, clk)

	for i := 0; i < 3; i++ {
		clk.Advance(time.Second)
		if _, err := app.Sched.Tick(ctx); err != nil && !errors.Is(err, ctxmd.ErrNeedsSandbox) {
			t.Fatalf("tick error = %v, want nil or ErrNeedsSandbox", err)
		}
	}
	var ok int
	Query(t, app, `SELECT COUNT(*) FROM runs WHERE status = 'ended' AND outcome = 'ok'`, &ok)
	var st string
	Query(t, app, `SELECT COALESCE(json_extract(bp, '$.state'), '') FROM requirements WHERE id = '`+ReqID+`'`, &st)
	if ok != 0 || st != "test_planning" {
		t.Errorf("%d runs ended ok, state %s: nothing may launch or advance without srt", ok, st)
	}
}
