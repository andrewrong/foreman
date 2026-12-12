package e2e

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

// retryWorld is a blueprint requirement that the privacy gate refuses twice with
// the same signature (B43, handed_off) and whose retry round rewrites the commits
// that hold the digest. step ticks until the requirement is in the given state.
func retryWorld(t *testing.T) (a *app.App, contexts map[string]string, step func(until string, max int)) {
	a, contexts, step, _, _ = retryWorldFull(t)
	return a, contexts, step
}

// retryWorldFull is retryWorld that also returns the scenario clock and the
// configuration the app was composed with.
func retryWorldFull(t *testing.T) (a *app.App, contexts map[string]string, step func(until string, max int), clk *clock.Fake, cfg app.Config) {
	_, a, contexts, step, clk, cfg = retryWorldFix(t)
	return a, contexts, step, clk, cfg
}

// retryWorldFix is retryWorldFull that also returns the fixture (its remote).
func retryWorldFix(t *testing.T) (f *Fixture, a *app.App, contexts map[string]string, step func(until string, max int), clk *clock.Fake, cfg app.Config) {
	return retryWorldTweaked(t, nil)
}

// retryWorldTweaked is retryWorldFix where tweak (when set) may change the
// script of the retry round's coder.
func retryWorldTweaked(t *testing.T, tweak func(*scripted.Script)) (f *Fixture, a *app.App, contexts map[string]string, step func(until string, max int), clk *clock.Fake, cfg app.Config) {
	digest := "gh" + "p_" + "R7kQ2mX9vL4tP8wZ3bN6cD1fG5hJ0sA2yU9a" // built at run time: the gate would refuse the file otherwise
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{
		"sum.go": SumGo, "sum_test.go": SumTst,
		"rules.txt": "token: " + digest + "\n",
	}))
	// Repair round 1 changes something else and leaves the digest: same signature, hand-off.
	same := CoderCommits("tidy", map[string]string{"notes.txt": "tidy\n"})
	same.NeedFresh = true // every repair round starts a new session (D-301)
	q.Push(api.RoleCoder, same)
	// The retry round rewrites the commits that hold the digest.
	fix := CoderCommits("drop the digest", map[string]string{"sum.go": SumGo, "notes.txt": "tidy\n"})
	fix.Actions = append([]scripted.Action{{Git: []string{"reset", "-q", "--soft", "HEAD~2"}}, {Git: []string{"rm", "-q", "-f", "rules.txt"}}}, fix.Actions...)
	fix.NeedFresh = true // every repair round starts a new session (D-301)
	if tweak != nil {
		tweak(&fix)
	}
	q.Push(api.RoleCoder, fix)
	f, a, clk, cfg = worldWith(t, q, 0)
	insertBlueprintReq(t, a)

	contexts = map[string]string{}
	step = func(until string, max int) {
		t.Helper()
		var st string
		for tick := 1; tick <= max && st != until; tick++ {
			clk.Advance(5 * time.Second)
			if _, err := a.Sched.Tick(context.Background()); err != nil {
				t.Fatalf("tick %d: %v", tick, err)
			}
			a.Sched.WaitSessions()
			ms, _ := filepath.Glob(filepath.Join(f.Home, "runs", "*", "context.md"))
			for _, m := range ms {
				if b, err := os.ReadFile(m); err == nil {
					contexts[filepath.Base(filepath.Dir(m))] = string(b)
				}
			}
			Query(t, a, `SELECT COALESCE(json_extract(bp, '$.state'), 'drafted') FROM requirements WHERE id = 'R-m1'`, &st)
		}
		if st != until {
			t.Fatalf("blueprint state %q, want %s", st, until)
		}
	}
	return f, a, contexts, step, clk, cfg
}

// TestBlueprintContinueRetriesWithoutPush: a blueprint requirement whose check is
// refused by the privacy gate twice with the same signature is handed off (B43).
// `foreman continue` with the branch untouched used to be refused, so the owner
// had to push by hand (R-optdesk-76); now it starts a fresh repair round (B101,
// D-243): the repair coder sees the failure, rewrites the commit and the
// requirement reaches done. The hand-off notice carried a retry ask, which is
// closed once the requirement left handed_off.
func TestBlueprintContinueRetriesWithoutPush(t *testing.T) {
	t.Parallel()
	a, contexts, step := retryWorld(t)
	step("handed_off", 200)
	var open int
	Query(t, a, `SELECT count(*) FROM asks WHERE req_id = 'R-m1' AND status = 'open' AND options LIKE '%retry%'`, &open)
	if open != 1 {
		t.Fatalf("%d open retry asks after the hand-off, want 1", open)
	}

	msg, err := a.Resume(context.Background(), "R-m1")
	if err != nil {
		t.Fatalf("continue with an untouched branch: %v", err)
	}
	if !strings.Contains(msg, "重试") {
		t.Errorf("continue message %q does not say it retried", msg)
	}
	if got := bpField(t, a, "$.repair_rounds"); got != "1" {
		t.Errorf("repair_rounds %s after the retry, want 1", got)
	}
	Query(t, a, `SELECT count(*) FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &open)
	if open != 0 {
		t.Errorf("%d asks still open after the retry", open)
	}

	step("done", 200)
	var last string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id) DESC, id DESC LIMIT 1`, &last)
	prev := Sections(contexts[last])["Previous failure"]
	for _, want := range []string{"privguard", "rules.txt@", "amend or squash"} {
		if !strings.Contains(prev, want) {
			t.Errorf("retry coder's Previous failure lacks %q:\n%s", want, prev)
		}
	}
}

// TestBlueprintHandoffRetryButton: the "重试" button of the hand-off notice is a
// real ask whose callback data fits Telegram's limit; a tap runs the same retry
// as `foreman continue` (B101) and the requirement reaches done (D-243).
func TestBlueprintHandoffRetryButton(t *testing.T) {
	t.Parallel()
	a, _, step := retryWorld(t)
	step("handed_off", 200)
	ctx := context.Background()
	st := ask.Store{DB: a.Stores.Work}
	var id string
	Query(t, a, `SELECT id FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &id)
	row, err := st.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := row.Ask.Validate(); err != nil {
		t.Fatalf("hand-off ask breaks the D-012 format: %v", err)
	}
	found := false
	for _, o := range row.Ask.Options {
		found = found || (o.ID == "retry" && o.Label == "重试")
	}
	if !found {
		t.Fatalf("no 重试 button in %+v", row.Ask.Options)
	}
	if cd := ask.CallbackData(id, "retry"); len(cd) > 64 {
		t.Errorf("callback data %q is %d bytes, Telegram allows 64", cd, len(cd))
	}
	an := ask.Answerer{Store: st, Deliver: func(ctx context.Context, req, askID, opt string) error {
		return a.Sched.Drafts().Blueprint().OwnerAnswer(ctx, req, askID, opt)
	}}
	if res, err := an.Answer(ctx, id, "retry"); err != nil || res.Stale {
		t.Fatalf("tap: %+v, %v", res, err)
	}
	if got := bpField(t, a, "$.repair_rounds"); got != "1" {
		t.Errorf("repair_rounds %s after the tap, want 1", got)
	}
	step("done", 200)
}
