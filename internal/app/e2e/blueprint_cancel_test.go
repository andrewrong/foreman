package e2e

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/pipeline/state"
)

// cancelWorld is a blueprint world whose L1 never finishes, so the requirement
// reaches ci_wait with a pull request open.
func cancelWorld(t *testing.T) (*app.App, *clock.Fake, *FakeGitHub) {
	t.Helper()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	gh, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	gh.Pending = true
	cfg := f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {})
	cfg.ScriptFor, cfg.SessionMaxTurns = q.Pick, 50
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a, clk, gh
}

func notices(t *testing.T, a *app.App, kind string) (n int, msg string) {
	t.Helper()
	Query(t, a, `SELECT count(*), COALESCE(max(message), '') FROM notify_queue WHERE req_id = 'R-m1' AND kind = '`+kind+`'`, &n, &msg)
	return n, msg
}

// TestBlueprintCancelCleansUp: `foreman cancel` of a blueprint requirement
// that has a pull request open ends its work and the reconciler then closes the
// pull request, deletes the remote branch and releases the session repository;
// the owner gets one notice; a second cancel is a no-op with a clear reply and
// sends no second notice (D-261).
func TestBlueprintCancelCleansUp(t *testing.T) {
	t.Parallel()
	a, clk, gh := cancelWorld(t)
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 200, "ci_wait")
	ctx := context.Background()
	for i, prs := 0, 0; i < 30 && prs == 0; i++ { // the ci_watch run opens the pull request
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		a.Sched.WaitSessions()
		Query(t, a, `SELECT count(*) FROM pull_requests WHERE req_id = 'R-m1' AND state = 'open'`, &prs)
	}
	msg, err := a.Cancel(ctx, ReqID)
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	for i := 0; i < 6; i++ {
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		a.Sched.WaitSessions()
	}
	gh.Mu.Lock()
	prState, deleted := "none", strings.Join(gh.DeletedBranches, ",")
	if gh.Pr != nil {
		prState = gh.Pr.State
	}
	gh.Mu.Unlock()
	if prState != "closed" || deleted != "foreman/"+ReqID {
		t.Errorf("after cancel: PR state %q, deleted branches %q, want closed and foreman/%s", prState, deleted, ReqID)
	}
	var local, repo string
	Query(t, a, `SELECT p.state, r.session_repo_state FROM requirements r JOIN pull_requests p ON p.req_id = r.id WHERE r.id = 'R-m1'`, &local, &repo)
	if local != "closed" || repo != "released" {
		t.Errorf("rows: pull request %q, session repo %q, want closed and released", local, repo)
	}
	n, text := notices(t, a, "cancelled")
	if n != 1 || !strings.Contains(text, ReqID) {
		t.Errorf("%d cancel notices %q, want one naming %s", n, text, ReqID)
	}
	if !strings.Contains(msg, ReqID) {
		t.Errorf("cancel reply %q does not name %s", msg, ReqID)
	}

	again, err := a.Cancel(ctx, ReqID)
	if err != nil {
		t.Fatalf("second cancel must be a no-op, got %v", err)
	}
	if !strings.Contains(again, "已") || !strings.Contains(again, ReqID) {
		t.Errorf("second cancel reply %q does not say it was already over", again)
	}
	if n, _ := notices(t, a, "cancelled"); n != 1 {
		t.Errorf("%d cancel notices after the second cancel, want still 1", n)
	}
	if _, err := a.Cancel(ctx, "R-nope"); err == nil {
		t.Error("cancel of an unknown requirement was accepted")
	}
}

// TestBlueprintHandoffCallbacksAreIdempotent: the retry and the abandon button
// of a hand-off notice, tapped twice (Telegram redelivers, the owner double
// taps), act once: the second tap is stale, not an error and not a second
// transition (D-261).
func TestBlueprintHandoffCallbacksAreIdempotent(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		option string
		check  func(t *testing.T, a *app.App)
	}{
		{"retry", func(t *testing.T, a *app.App) {
			if got := bpField(t, a, "$.repair_rounds"); got != "1" {
				t.Errorf("repair_rounds %s after two retry taps, want 1", got)
			}
		}},
		{"drop", func(t *testing.T, a *app.App) {
			if got := bpField(t, a, "$.state"); got != "dropped" {
				t.Errorf("state %q after two abandon taps, want dropped", got)
			}
		}},
	} {
		t.Run(c.option, func(t *testing.T) {
			a, _, step := retryWorld(t)
			step("handed_off", 200)
			ctx := context.Background()
			st := ask.Store{DB: a.Stores.Work}
			var id string
			Query(t, a, `SELECT id FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &id)
			an := ask.Answerer{Store: st, Deliver: func(ctx context.Context, req, askID, opt string) error {
				return a.Sched.Drafts().Blueprint().OwnerAnswer(ctx, req, askID, opt)
			}}
			if res, err := an.Answer(ctx, id, c.option); err != nil || res.Stale {
				t.Fatalf("first tap: %+v, %v", res, err)
			}
			res, err := an.Answer(ctx, id, c.option)
			if err != nil || !res.Stale {
				t.Fatalf("second tap: %+v, %v, want a stale no-op", res, err)
			}
			c.check(t, a)
		})
	}
}
