package e2e

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
)

// tickUntilDone ticks the scheduler (at most 40 times) until every step is done.
func tickUntilDone(t *testing.T, ctx context.Context, app *app.App, clk *clock.Fake) bool {
	t.Helper()
	done := false
	for tick := 1; tick <= 120 && !done; tick++ {
		clk.Advance(5 * time.Second) // D-119: CI is polled once a minute
		if _, err := app.Sched.Tick(ctx); err != nil {
			t.Fatalf("tick %d: %v", tick, err)
		}
		app.Sched.WaitSessions() // a real process exit, not a sleep
		var open int
		Query(t, app, `SELECT COUNT(*) FROM steps WHERE state <> 'done'`, &open)
		done = open == 0
	}
	return done
}

// TestM1FastLane runs one size-s requirement end to end: queued -> code (a
// scripted model makes a real commit) -> check (real `go test` in the
// integration checkout) -> review (scripted approve) -> merge-back with a
// Step-Id trailer -> push to a local bare remote -> PR on a fake GitHub ->
// L1 poll -> merge under the merge-slot lease -> done.
func TestM1FastLane(t *testing.T) {
	t.Parallel()
	f := NewFixture(t)
	ctx := context.Background()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	mainBefore := f.RemoteSHA("refs/heads/main")

	var rows []string
	gh, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, func(stepID string, ev state.Event, out state.Outcome) {
		rows = append(rows, out.RowID)
		t.Logf("transition %-8s %-12s -> RowID %-4s state=%s stage=%s reason=%s", stepID, ev.Name, out.RowID, out.To.State, out.To.Stage, out.To.Reason)
	})
	app, err := app.Compose(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	Seed(t, app, clk)

	done := tickUntilDone(t, ctx, app, clk)
	t.Logf("RowIDs hit: %s", strings.Join(rows, " "))
	if !done {
		t.Fatalf("not done after 40 ticks; rows: %v", rows)
	}

	// Every expected row, in order (S02 and S10 belong to the integrate step
	// waiting for its dependency; other rows may be interleaved).
	want := []string{"S04", "S40", "S05", "S41", "S06", "S42", "S10", "S07", "S29", "S08", "S44"}
	if !ContainsInOrder(rows, want) {
		t.Errorf("rows %v do not contain %v in order", rows, want)
	}
	if !slices.Contains(rows, "S02") {
		t.Errorf("integrate step never waited for its dependency (S02): %v", rows)
	}

	// Requirement state: both steps done, PR merged. The derived phase is
	// "reporting": the feedback report (not part of M1) would make it "done".
	var prState string
	var prNumber int
	var prHead string
	Query(t, app, `SELECT state, number, head_sha FROM pull_requests WHERE req_id = 'R-m1'`, &prState, &prNumber, &prHead)
	if prState != "merged" || prNumber != 7 {
		t.Errorf("pull request: state %s number %d", prState, prNumber)
	}
	var reqStatus string
	var prs, mergedPRs, steps int
	Query(t, app, `SELECT status FROM requirements WHERE id = 'R-m1'`, &reqStatus)
	Query(t, app, `SELECT COUNT(*), COALESCE(SUM(state = 'merged'), 0) FROM pull_requests`, &prs, &mergedPRs)
	Query(t, app, `SELECT COUNT(*) FROM steps`, &steps)
	phase := validate.DerivedPhase(validate.PhaseInput{Status: model.ReqStatus(reqStatus), HasPR: prs > 0,
		AllPRsMerged: prs == mergedPRs, HasSteps: steps > 0})
	if phase != model.PhaseReporting {
		t.Errorf("derived phase %s, want reporting", phase)
	}

	// The work step: a squashed commit with the Step-Id trailer on the
	// requirement branch of the remote.
	branchSHA := f.RemoteSHA("refs/heads/foreman/" + ReqID)
	if prHead != branchSHA {
		t.Errorf("PR head %s, remote branch %s", prHead, branchSHA)
	}
	var commit string
	Query(t, app, `SELECT commit_sha FROM steps WHERE id = 'R-m1/S1'`, &commit)
	if commit != branchSHA {
		t.Errorf("step commit_sha %s, branch tip %s", commit, branchSHA)
	}
	msg, _ := f.Git.Line(ctx, f.Remote, "log", "-1", "--format=%B", branchSHA)
	if !strings.HasSuffix(msg, "Step-Id: "+Step1) {
		t.Errorf("tip message %q lacks the Step-Id trailer", msg)
	}
	if n, _ := f.Git.Line(ctx, f.Remote, "rev-list", "--count", "refs/heads/main..refs/heads/foreman/"+ReqID); n != "1" {
		t.Errorf("requirement branch has %s commits beyond main, want the one squashed step commit", n)
	}
	var l0 string
	Query(t, app, `SELECT last_l0_sha FROM requirements WHERE id = 'R-m1'`, &l0)
	if l0 == "" {
		t.Error("last_l0_sha not recorded by check_pass")
	}

	// D-050: foremand pushed only foreman/<req id>; main is untouched.
	if got := f.RemoteSHA("refs/heads/main"); got != mainBefore {
		t.Errorf("default branch moved: %s -> %s", mainBefore, got)
	}
	refs, _ := f.Git.Run(ctx, f.Remote, "for-each-ref", "--format=%(refname)", "refs/heads")
	if strings.Fields(refs)[0] != "refs/heads/foreman/"+ReqID || len(strings.Fields(refs)) != 2 {
		t.Errorf("remote branches: %q", refs)
	}

	// The fake GitHub saw one create-PR and one merge pinned to the head.
	if len(gh.Created) != 1 || gh.Created[0].Head != "foreman/"+ReqID || gh.Created[0].Base != "main" {
		t.Errorf("created PRs: %+v", gh.Created)
	}
	if len(gh.Merges) != 1 || gh.Merges[0]["sha"] != branchSHA {
		t.Errorf("merges: %+v, want head %s", gh.Merges, branchSHA)
	}

	// Runs: one coder, one check, one reviewer, one ci_watch, one merge, all ended.
	var runs, ended int
	Query(t, app, `SELECT COUNT(*), SUM(status = 'ended') FROM runs`, &runs, &ended)
	if runs != 5 || ended != 5 {
		t.Errorf("runs %d ended %d, want 5/5", runs, ended)
	}
	var usage string
	Query(t, app, `SELECT usage FROM runs WHERE role = 'coder'`, &usage)
	if !strings.Contains(usage, `"output_tokens":200`) {
		t.Errorf("coder usage %s", usage)
	}
	// Every lease was settled or released: nothing left reserved.
	if open := cfg.Ledger.Open(); len(open) != 0 {
		t.Errorf("unsettled reservations: %+v", open)
	}
}

func TestComposeRefusesNilLedgerAndLongHome(t *testing.T) {
	t.Parallel()
	if _, err := app.NewGate(gate.Options{}); err == nil {
		t.Fatal("gate built without a ledger")
	}
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(string) string { return "" })
	cfg := f.Config(clk, ghURL, nil)
	cfg.Ledger = nil
	if _, err := app.Compose(context.Background(), cfg); err == nil {
		t.Fatal("Compose accepted a nil Ledger")
	}
	cfg = f.Config(clk, ghURL, nil)
	cfg.Home = "/tmp/" + strings.Repeat("x", 60)
	if _, err := app.Compose(context.Background(), cfg); err == nil {
		t.Fatal("Compose accepted a FOREMAN_HOME too long for the srt socket path")
	}
	// D-074: session_git is an owner key; there is no built-in identity.
	cfg = f.Config(clk, ghURL, nil)
	cfg.SessionGit = wsgit.Identity{}
	if _, err := app.Compose(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "session_git") {
		t.Fatalf("Compose without session_git: %v", err)
	}
}
