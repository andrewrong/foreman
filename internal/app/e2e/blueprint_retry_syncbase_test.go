package e2e

import (
	"context"
	"database/sql"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/scripted"
)

// test:e2e-retry-session-holds-merged-main (D-413): a requirement is handed off,
// a prerequisite then merges to main, and the owner answers "retry". The retried
// coder session starts in a repository that holds the prerequisite's file: its
// first action asserts that in its own working copy (the run fails otherwise),
// and the requirement reaches done. Before D-413 the session repository stayed at
// the old base and the coder saw the repository unchanged (R-optdesk-219).
func TestE2eRetrySessionHoldsMergedMain(t *testing.T) {
	t.Parallel()
	f, a, _, step, _, _ := RetryWorldTweaked(t, func(fix *scripted.Script) {
		*fix = CoderCommits("work on top of the prerequisite", map[string]string{"sum.go": SumGo, "sum_test.go": SumTst, "notes.txt": "tidy\n"})
		fix.NeedFresh = true // every repair round starts a new session (D-301)
		fix.Actions = append([]scripted.Action{{Git: []string{"cat-file", "-e", "HEAD:prereq.txt"}}}, fix.Actions...)
	})
	step("handed_off", 200)
	// The hold left the session repository where it was cut: no commits of the coder
	// that are not merged back (as a coder that stopped on a spec conflict leaves it).
	var repo string
	Query(t, a, `SELECT session_repo FROM requirements WHERE id = 'R-m1'`, &repo)
	f.Must(f.Git.Run(context.Background(), repo, "reset", "-q", "--hard", "main"))
	head, err := f.Git.Line(context.Background(), repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Stores.Work.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE requirements SET bp = json_set(bp, '$.handoff_head', ?) WHERE id = 'R-m1'`, head)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.PushMain(map[string]string{"prereq.txt": "added by the prerequisite\n"}, "prerequisite merged")
	ctx := context.Background()
	var id string
	Query(t, a, `SELECT id FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &id)
	if err := a.Sched.Drafts().Blueprint().OwnerAnswer(ctx, "R-m1", id, "retry"); err != nil {
		t.Fatal(err)
	}
	step("done", 200)
}
