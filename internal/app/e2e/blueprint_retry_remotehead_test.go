package e2e

import (
	"context"
	"database/sql"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// retryAfterRemoteMerge hands the requirement off, then makes the remote hold
// the branch as after a CI failure on a merge-main commit: the branch is pushed,
// GitHub's update-branch adds a merge commit, and that commit is what the
// hand-off recorded (the CI event's PR head) while the session repository's
// branch ref still points at the pre-merge commit. humanPush then adds one more
// commit to the remote branch after the hand-off, as the owner would. It
// answers "retry" like the Telegram button and returns the repair rounds left.
func retryAfterRemoteMerge(t *testing.T, humanPush bool) string {
	f, a, _, step, _, _ := retryWorldFix(t)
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
	return bpField(t, a, "$.repair_rounds")
}

// test:e2e-retry-compares-remote-head (D-318): the hand-off's recorded head is
// a merge commit that exists on the remote while the session repository's
// branch lags; the owner's retry with no push is B101 (a new repair round,
// repair_rounds 1), not B97 (repair_rounds stays at the cap and only the check
// reruns), and the retry round reaches done.
func TestE2eRetryComparesRemoteHead(t *testing.T) {
	t.Parallel()
	if got := retryAfterRemoteMerge(t, false); got != "1" {
		t.Errorf("repair_rounds %s after a retry on the unchanged remote head, want 1 (B101)", got)
	}
}

// A commit the owner pushed after the hand-off is still B97 (checking, rounds at cap).
func TestE2eRetryMovedRemoteHeadChecks(t *testing.T) {
	t.Parallel()
	if got := retryAfterRemoteMerge(t, true); got != "2" {
		t.Errorf("repair_rounds %s after a retry on a pushed head, want 2 (B97)", got)
	}
}
