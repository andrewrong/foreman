package e2e

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// TestBlueprintSingleSessionToMerge runs one blueprint requirement from the drafted
// state to a merged pull request with the real wiring: Tick -> bpexec -> the
// scripted coder, the real L0 check, the scripted reviewer, the fake GitHub's
// CI and merge. Nothing here is a step: the requirement has none.
func TestBlueprintSingleSessionToMerge(t *testing.T) {
	t.Parallel()
	f, a, clk := blueprintWorld(t)
	ctx := context.Background()
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 120, "done")
	var roles string
	Query(t, a, `SELECT group_concat(role, ' ') FROM (SELECT role FROM runs WHERE req_id = 'R-m1' AND status = 'ended' AND step_id IS NULL ORDER BY length(id), id)`, &roles)
	if roles != "coder check reviewer ci_watch merge" {
		t.Errorf("ended runs %q, want coder check reviewer ci_watch merge", roles)
	}
	var prState string
	var n int
	Query(t, a, `SELECT state, number FROM pull_requests WHERE req_id = 'R-m1'`, &prState, &n)
	if prState != "merged" || n != 7 {
		t.Errorf("pull request: state %s number %d, want merged 7", prState, n)
	}
	if commits, _ := f.Git.Line(ctx, f.Remote, "rev-list", "--count", "refs/heads/main..refs/heads/foreman/"+ReqID); strings.TrimSpace(commits) != "1" {
		t.Errorf("requirement branch has %s commits beyond main, want 1", commits)
	}
	// D-331: the merge is recorded for live tracking: the squash commit and the
	// files the merge changed, which the path rules and the keeper's report read.
	var sha, files, st string
	Query(t, a, `SELECT merge_sha, files, state FROM req_live WHERE req_id = 'R-m1'`, &sha, &files, &st)
	if sha != "m3rged" || files == "[]" || st != "pending" {
		t.Errorf("req_live: sha %q files %s state %s, want m3rged, some files, pending", sha, files, st)
	}
}

// TestBlueprintHoldAnswered: a requirement whose cost is already over its cap
// holds at dispatch and asks the owner; the owner's raise (through the real
// answer path) lets it run on to merged. A hold left alone is reminded once
// after 4h and keeps waiting.
func TestBlueprintHoldAnswered(t *testing.T) {
	t.Parallel()
	_, a, clk := blueprintWorld(t)
	ctx := context.Background()
	insertBlueprintReq(t, a)
	sqlExec(t, a, `UPDATE requirements SET bp = json_object('state', 'drafted', 'cost_cap', 5, 'cost_raises', 1, 'turn_ceiling', 100, 'cost_by_role', json_object('coder', 5.5))`)
	driveBlueprint(t, a, clk, 10, "hold_cost")
	var ask string
	Query(t, a, `SELECT id FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &ask)
	clk.Advance(5 * time.Hour)
	driveBlueprint(t, a, clk, 3, "hold_cost")
	var reminders int
	Query(t, a, `SELECT count(*) FROM notify_queue WHERE kind = 'remind' AND req_id = 'R-m1'`, &reminders)
	if reminders != 1 {
		t.Fatalf("%d reminders after the hold passed 4h, want 1", reminders)
	}
	clk.Advance(5 * time.Hour)
	driveBlueprint(t, a, clk, 3, "hold_cost")
	Query(t, a, `SELECT count(*) FROM notify_queue WHERE kind = 'remind' AND req_id = 'R-m1'`, &reminders)
	if reminders != 1 {
		t.Fatalf("%d reminders after a second 4h, want still 1", reminders)
	}
	if err := a.Sched.Drafts().Blueprint().OwnerAnswer(ctx, ReqID, ask, "raise"); err != nil {
		t.Fatal(err)
	}
	driveBlueprint(t, a, clk, 120, "done")
}

// TestBlueprintWaitsForPredecessor: a requirement behind an unmerged
// prerequisite waits (B04) and goes on once the prerequisite merges (B10).
func TestBlueprintWaitsForPredecessor(t *testing.T) {
	t.Parallel()
	_, a, clk := blueprintWorld(t)
	insertBlueprintReq(t, a)
	sqlExec(t, a, `UPDATE requirements SET after = '[{"req":"R-prior"}]'`)
	driveBlueprint(t, a, clk, 6, "waiting")
	prior := model.Requirement{ID: "R-prior", Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowLegacy,
		SpecVersion: 1, Branch: "foreman/R-prior", Hold: model.HoldParked, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "prior", Goal: "prior"}}
	if err := state.InsertRequirement(context.Background(), a.Stores.Work, prior); err != nil {
		t.Fatal(err)
	}
	sqlExec(t, a, `INSERT INTO pull_requests (req_id, number, head_branch, state) VALUES ('R-prior', 1, 'foreman/R-prior', 'merged')`)
	driveBlueprint(t, a, clk, 120, "done")
}

// TestBlueprintCheckSurvivesTicks: an L0 run that is still in flight at the next
// Tick is left alone (D-239). The run starts in one Tick and ends one Tick later
// (the check outlives a Tick, as the real one does); the requirement has no step,
// so the legacy reconciler's prune of runs it does not drive must not touch it.
// Before D-239 every Tick cancelled and restarted it and the requirement stayed
// in checking for good.
func TestBlueprintCheckSurvivesTicks(t *testing.T) {
	t.Parallel()
	var late [][]func() // the L0 runs queued by the last Tick, run one Tick after
	var queued []func()
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {})
	cfg.SpawnCheck = func(run func()) { queued = append(queued, run) }
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	insertBlueprintReq(t, a)
	var st string
	for tick := 1; tick <= 150 && st != "done"; tick++ {
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(context.Background()); err != nil {
			t.Fatalf("tick %d: %v", tick, err)
		}
		a.Sched.WaitSessions()
		for _, runs := range late { // started a Tick ago: ends now
			for _, run := range runs {
				run()
			}
		}
		late, queued = [][]func(){queued}, nil
		Query(t, a, `SELECT COALESCE(json_extract(bp, '$.state'), 'drafted') FROM requirements WHERE id = 'R-m1'`, &st)
	}
	if st != "done" {
		t.Fatalf("blueprint state %q after 150 ticks, want done: the in-flight check was cancelled by a later Tick", st)
	}
}

func blueprintWorld(t *testing.T) (*Fixture, *app.App, *clock.Fake) {
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	a, err := app.Compose(context.Background(), f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return f, a, clk
}

// driveBlueprint ticks until R-m1's machine is in want.
func driveBlueprint(t *testing.T, a *app.App, clk *clock.Fake, max int, want string, afterTick ...func()) {
	t.Helper()
	var st string
	for tick := 1; tick <= max && st != want; tick++ {
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(context.Background()); err != nil {
			t.Fatalf("tick %d: %v", tick, err)
		}
		a.Sched.WaitSessions()
		for _, f := range afterTick {
			f()
		}
		Query(t, a, `SELECT COALESCE(json_extract(bp, '$.state'), 'drafted') FROM requirements WHERE id = 'R-m1'`, &st)
	}
	if st != want {
		var bp string
		Query(t, a, `SELECT bp FROM requirements WHERE id = 'R-m1'`, &bp)
		t.Fatalf("blueprint state %q after %d ticks, want %s; bp=%s", st, max, want, bp)
	}
}

// collectContexts is an afterTick hook that copies every run's context.md into
// out before the run directory is removed (D-086).
func collectContexts(f *Fixture, out map[string]string) func() {
	return func() {
		ms, _ := filepath.Glob(filepath.Join(f.Home, "runs", "*", "context.md"))
		for _, m := range ms {
			if b, err := os.ReadFile(m); err == nil {
				out[filepath.Base(filepath.Dir(m))] = string(b)
			}
		}
	}
}

func insertBlueprintReq(t *testing.T, a *app.App) {
	ctx := context.Background()
	req := model.Requirement{ID: ReqID, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/" + ReqID, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "add Sum", Goal: "Sum adds two ints", Change: []string{"sum.go"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When Sum(1,2) is called the system shall return 3",
				Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}}}
	if err := state.InsertRequirement(ctx, a.Stores.Work, req); err != nil {
		t.Fatal(err)
	}
}

func sqlExec(t *testing.T, a *app.App, q string) {
	t.Helper()
	err := a.Stores.Work.Write(context.Background(), func(tx *sql.Tx) error { _, err := tx.Exec(q); return err })
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// TestBlueprintCancelEndsRun: `foreman cancel` of a blueprint requirement in
// checking with its L0 run in flight drops it (B99), ends the run and the
// later Ticks neither restart the check nor leave the requirement live. A
// blueprint requirement has no step, so the legacy cancel refused it for ever.
func TestBlueprintCancelEndsRun(t *testing.T) {
	t.Parallel()
	var queued []func()
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {})
	cfg.SpawnCheck = func(run func()) { queued = append(queued, run) } // the L0 run never finishes by itself
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	ctx := context.Background()
	insertBlueprintReq(t, a)
	var st string
	for tick := 1; tick <= 60 && (st != "checking" || len(queued) == 0); tick++ {
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(ctx); err != nil {
			t.Fatalf("tick %d: %v", tick, err)
		}
		a.Sched.WaitSessions()
		Query(t, a, `SELECT COALESCE(json_extract(bp, '$.state'), 'drafted') FROM requirements WHERE id = 'R-m1'`, &st)
	}
	if st != "checking" || len(queued) == 0 {
		t.Fatalf("state %q with %d checks started, want checking with the L0 run in flight", st, len(queued))
	}
	msg, err := a.Cancel(ctx, ReqID)
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if !strings.Contains(msg, ReqID) {
		t.Errorf("cancel reply %q does not name %s", msg, ReqID)
	}
	for tick := 0; tick < 5; tick++ {
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		a.Sched.WaitSessions()
	}
	for _, run := range queued {
		run() // the cancelled check ends without touching the dropped requirement
	}
	var live, started int
	Query(t, a, `SELECT COALESCE(json_extract(bp, '$.state'), 'drafted'), (SELECT count(*) FROM runs WHERE req_id = 'R-m1' AND status IN ('pending', 'running', 'killing')),
		(SELECT count(*) FROM runs WHERE req_id = 'R-m1' AND role = 'check') FROM requirements WHERE id = 'R-m1'`, &st, &live, &started)
	if st != "dropped" || live != 0 {
		t.Errorf("after cancel: state %q, %d runs still live, want dropped and none", st, live)
	}
	if started != 1 {
		t.Errorf("%d check runs in all, want the one that was cancelled", started)
	}
	if _, err := a.Cancel(ctx, ReqID); err != nil {
		t.Errorf("a second cancel of a dropped requirement must be a no-op (D-261), got %v", err)
	}
}
