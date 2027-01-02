package notice

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
)

// test:external-commit-rewritten-to-merge (D-741): someone else pushes to the
// pull request while CI runs. The new head is taken at once; the merge gate
// refuses it without a coder, asking for a rewrite or a cancel; the rewritten
// branch is adopted on continue and merged.
func TestExternalCommitRewrittenToMerge(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	gh, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, nil)
	cfg.ScriptFor, cfg.SessionMaxTurns = q.Pick, 50
	cfg.Leaks = leaks.Scanner{Argv: []string{newSwitchedScanner(t).path()}}
	a, err := app.Compose(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	writeList(t, app.TermsPath(cfg.Home), "fixtureownerword\nquxmarker\n")
	Seed(t, a, clk)
	gh.Set(func() { gh.Pending = true })
	DriveBlueprint(t, a, clk, 120, "ci_wait")
	for range 120 {
		if len(gh.Created) > 0 {
			break
		}
		tickOnce(t, a, clk)
	}

	branch := "foreman/" + ReqID
	ours := f.RemoteSHA("refs/heads/" + branch)
	outside := t.TempDir()
	testkit.Git(t, outside, "clone", "-q", "-b", branch, f.Remote, ".")
	testkit.WriteFile(t, filepath.Join(outside, "outside.txt"), "one\nfor quxmarker\n")
	testkit.Git(t, outside, "add", "-A")
	testkit.Git(t, outside, "commit", "-q", "-m", "by hand")
	testkit.Git(t, outside, "push", "-q")
	external := f.RemoteSHA("refs/heads/" + branch)

	// Well inside the 35m CI bound: the pushed head passes CI and reaches the gate.
	gh.Set(func() { gh.Pending = false })
	DriveBlueprint(t, a, clk, 120, "handed_off")
	var head string
	Query(t, a, `SELECT head_sha FROM pull_requests WHERE req_id = '`+ReqID+`'`, &head)
	why := holdText(t, a)
	if len(gh.Merges) != 0 || head != external {
		t.Fatalf("merges %v, recorded head %s (pushed %s, ours %s), asked %q", gh.Merges, head, external, ours, why)
	}
	for _, want := range []string{"outside.txt@" + external[:8], ":2", "改写", "取消"} {
		if !strings.Contains(why, want) {
			t.Errorf("ask lacks %q: %s", want, why)
		}
	}
	for _, not := range []string{"quxmarker", "重试", "修一轮", "never started"} {
		if strings.Contains(why, not) {
			t.Errorf("ask holds %q: %s", not, why)
		}
	}

	// Continuing without a rewrite refuses again, with no coder (the queue is empty).
	resume := func() {
		t.Helper()
		if _, err := a.Resume(ctx, ReqID, ""); err != nil {
			t.Fatal(err)
		}
	}
	resume()
	DriveBlueprint(t, a, clk, 120, "handed_off")
	if len(gh.Merges) != 0 {
		t.Fatalf("merged the refused head: %v", gh.Merges)
	}

	// The pusher drops the commit; the branch is behind what foreman has.
	testkit.Git(t, outside, "reset", "-q", "--hard", ours)
	testkit.WriteFile(t, filepath.Join(outside, "outside.txt"), "one\n")
	testkit.Git(t, outside, "add", "-A")
	testkit.Git(t, outside, "commit", "-q", "-m", "by hand, rewritten")
	testkit.Git(t, outside, "push", "-q", "-f")
	rewritten := f.RemoteSHA("refs/heads/" + branch)
	resume()
	DriveBlueprint(t, a, clk, 120, "done")
	if len(gh.Merges) != 1 || gh.Merges[0]["sha"] != rewritten {
		t.Fatalf("merge request %v, want one on %s", gh.Merges, rewritten)
	}
}

// test:external-commit-lost-handed-off (D-741): the remote branch going back
// past foreman's head while CI runs hands over at once and merges nothing.
func TestExternalCommitLostHandedOff(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	gh, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, nil)
	cfg.ScriptFor, cfg.SessionMaxTurns = q.Pick, 50
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	Seed(t, a, clk)
	gh.Set(func() { gh.Pending = true })
	DriveBlueprint(t, a, clk, 120, "ci_wait")
	for range 120 {
		if len(gh.Created) > 0 {
			break
		}
		tickOnce(t, a, clk)
	}
	testkit.Git(t, f.Remote, "update-ref", "refs/heads/foreman/"+ReqID, "refs/heads/main")
	gh.Set(func() { gh.Pending = false })
	DriveBlueprint(t, a, clk, 120, "handed_off")
	if why := holdText(t, a); len(gh.Merges) != 0 || !strings.Contains(why, "foreman 之外被改动") {
		t.Fatalf("merges %v, asked %q", gh.Merges, why)
	}
}
