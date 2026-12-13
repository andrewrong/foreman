package kit

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
)

// retryAfterRemoteMerge hands the requirement off, then makes the remote hold
// the branch as after a CI failure on a merge-main commit: the branch is pushed,
// GitHub's update-branch adds a merge commit, and that commit is what the
// hand-off recorded (the CI event's PR head) while the session repository's
// branch ref still points at the pre-merge commit. humanPush then adds one more
// commit to the remote branch after the hand-off, as the owner would. It
// answers "retry" like the Telegram button and returns the repair rounds left.
func RetryAfterRemoteMerge(t *testing.T, humanPush bool) string {
	f, a, _, step, _, _ := RetryWorldFix(t)
	step("handed_off", 200)
	ctx := context.Background()
	const branch = "foreman/R-m1"
	var repo string
	Query(t, a, `SELECT session_repo FROM requirements WHERE id = 'R-m1'`, &repo)
	f.Must(f.Git.Run(ctx, repo, "push", "-q", f.Remote, "refs/heads/"+branch+":refs/heads/"+branch))
	sessionHead, err := f.Git.Line(ctx, repo, "rev-parse", "refs/heads/"+branch)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.GithubUpdateBranch(branch); err != nil {
		t.Fatal(err)
	}
	merge := f.RemoteSHA("refs/heads/" + branch)
	if merge == sessionHead {
		t.Fatal("the remote merge commit equals the session head: the scenario has no lag")
	}
	err = a.Stores.Work.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE requirements SET bp = json_set(bp, '$.handoff_head', ?) WHERE id = 'R-m1'`, merge)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if humanPush {
		if err := f.GithubUpdateBranch(branch); err != nil {
			t.Fatal(err)
		}
	}
	var id string
	Query(t, a, `SELECT id FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &id)
	if err := a.Sched.Drafts().Blueprint().OwnerAnswer(ctx, "R-m1", id, "retry"); err != nil {
		t.Fatal(err)
	}
	return BpField(t, a, "$.repair_rounds")
}

// retryWorld is a blueprint requirement that the privacy gate refuses twice with
// the same signature (B43, handed_off) and whose retry round rewrites the commits
// that hold the digest. step ticks until the requirement is in the given state.
func RetryWorld(t *testing.T) (a *app.App, contexts map[string]string, step func(until string, max int)) {
	a, contexts, step, _, _ = RetryWorldFull(t)
	return a, contexts, step
}

// retryWorldFull is retryWorld that also returns the scenario clock and the
// configuration the app was composed with.
func RetryWorldFull(t *testing.T) (a *app.App, contexts map[string]string, step func(until string, max int), clk *clock.Fake, cfg app.Config) {
	_, a, contexts, step, clk, cfg = RetryWorldFix(t)
	return a, contexts, step, clk, cfg
}

// retryWorldFix is retryWorldFull that also returns the fixture (its remote).
func RetryWorldFix(t *testing.T) (f *Fixture, a *app.App, contexts map[string]string, step func(until string, max int), clk *clock.Fake, cfg app.Config) {
	return RetryWorldTweaked(t, nil)
}

// retryWorldTweaked is retryWorldFix where tweak (when set) may change the
// script of the retry round's coder.
func RetryWorldTweaked(t *testing.T, tweak func(*scripted.Script)) (f *Fixture, a *app.App, contexts map[string]string, step func(until string, max int), clk *clock.Fake, cfg app.Config) {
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
	f, a, clk, cfg = WorldWith(t, q, 0)
	InsertBlueprintReq(t, a)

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
