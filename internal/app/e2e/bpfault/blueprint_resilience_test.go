package bpfault

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/resource/ledger"
)

// TestBlueprintSilentSessionIsEnded: a blueprint coder session that goes quiet
// past the limit is killed and counted as silent (B29), and the session line
// goes on in a new run, as the legacy flow does (D-141, S84). A session still
// within the limit is left alone.
func TestBlueprintSilentSessionIsEnded(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	dir := t.TempDir()
	said, never := filepath.Join(dir, "said"), filepath.Join(dir, "never")
	for _, f := range []string{said, never} {
		if err := syscall.Mkfifo(f, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	q.Push(api.RoleCoder, scripted.Script{Actions: []scripted.Action{{Say: "working on it"},
		{Write: &scripted.Write{Path: said, Content: "x", NonAtomic: true}}, {Block: never}}})
	q.Push(api.RoleCoder, CoderCommits("second try", OkFiles()))
	_, a, clk, _ := WorldTuned(t, q, func(c *app.Config) {
		c.Run = schema.Run{SilentAfter: schema.Duration(15 * time.Minute), SilentBashGrace: schema.Duration(5 * time.Minute), KeepOKStreams: 20}
	})
	InsertBlueprintReq(t, a)
	// Sessions before the coder (none now) end by themselves, so each
	// tick waits for them; the coder blocks on its fifo, so the wait also ends at
	// its launch.
	for i := 0; i < 40 && q.Launches(api.RoleCoder) == 0; i++ {
		if err := BpTick(t, a, clk, false); err != nil {
			t.Fatal(err)
		}
		WaitSessionsOrLaunch(a, q.FirstLaunch(api.RoleCoder))
	}
	if q.Launches(api.RoleCoder) != 1 {
		t.Fatal("the coder session did not start")
	}
	if _, err := os.ReadFile(said); err != nil { // returns once the session has written its line
		t.Fatal(err)
	}
	_ = BpTick(t, a, clk, false) // the scheduler sees the stream as it is now
	clk.Advance(14 * time.Minute)
	_ = BpTick(t, a, clk, false)
	if n, st := CoderRuns(t, a); n != 1 || st != "running:" {
		t.Fatalf("coder runs %d %q after 14 quiet minutes, want the session left alone", n, st)
	}
	clk.Advance(2 * time.Minute)
	_ = BpTick(t, a, clk, true)
	if n := BpField(t, a, "$.counters.silent"); n != "1" {
		t.Errorf("silent counter %s, want 1", n)
	}
	DriveBlueprint(t, a, clk, 160, "done")
	var first, second string
	Query(t, a, `SELECT outcome FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id), id LIMIT 1`, &first)
	Query(t, a, `SELECT outcome FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id) DESC, id DESC LIMIT 1`, &second)
	if n, _ := CoderRuns(t, a); n != 2 || first != "infra" || second != "ok" {
		t.Errorf("coder runs %d, outcomes %s then %s, want an infra Run and then an ok one", n, first, second)
	}
}

// TestBlueprintUsageLimitPausesAndResumes (D-173, D-210): a coder session ends
// on the subscription's usage limit while the requirement is coding. Nothing is
// counted against it, the same Run goes back to pending, and no session starts
// during the pause; the requirement keeps its
// lease and session id throughout, and the later launch finishes it.
func TestBlueprintUsageLimitPausesAndResumes(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, scripted.Script{Actions: []scripted.Action{
		{Finish: &scripted.Finish{Turns: 1, IsError: true, Text: "You've hit your 5-hour limit"}}}})
	q.Push(api.RoleCoder, CoderCommits("after the reset", OkFiles()))
	_, a, clk, cfg := WorldTuned(t, q, func(c *app.Config) {
		c.Run = schema.Run{QuotaFallback: schema.Duration(30 * time.Minute), QuotaScarceFor: schema.Duration(time.Hour)}
	})
	InsertBlueprintReq(t, a)
	for i := 0; i < 20 && q.Launches(api.RoleCoder) == 0; i++ {
		if err := BpTick(t, a, clk, true); err != nil {
			t.Fatal(err)
		}
	}
	_ = BpTick(t, a, clk, true)
	if n, st := CoderRuns(t, a); q.Launches(api.RoleCoder) != 1 || n != 1 || st != "pending:" {
		t.Fatalf("after the usage limit: %d launches, runs %d %q; want one launch and the Run back to pending", q.Launches(api.RoleCoder), n, st)
	}
	if len(cfg.Ledger.Open()) == 0 {
		t.Error("the lease was given back at the pause, the session slot is lost")
	}
	for _, wait := range []time.Duration{10 * time.Minute, 19 * time.Minute} { // within the pause (31m)
		clk.Advance(wait)
		_ = BpTick(t, a, clk, true)
		_ = BpTick(t, a, clk, true)
		if q.Launches(api.RoleCoder) != 1 {
			t.Fatalf("a session started %v after the limit, want none during the pause", wait)
		}
		if st := BpField(t, a, "$.state"); st != "coding" {
			t.Fatalf("state %s during the pause, want coding", st)
		}
	}
	clk.Advance(3 * time.Minute) // the pause is over; the requirement already holds its slot, so the scarce window (new work) does not hold it
	DriveBlueprint(t, a, clk, 160, "done")
	for _, c := range []string{"infra", "bad_result", "silent"} {
		if n := BpField(t, a, "$.counters."+c); n != "" && n != "0" {
			t.Errorf("counter %s = %s, a usage limit must not count against the requirement", c, n)
		}
	}
	if n := BpField(t, a, "$.session_ids"); n != `["R-m1-s1"]` {
		t.Errorf("session ids %s, want the one session kept", n)
	}
	if n, st := CoderRuns(t, a); n != 1 || st != "ended:ok" {
		t.Errorf("coder runs %d %q, want the one Run ended ok", n, st)
	}
	if open := cfg.Ledger.Open(); len(open) != 0 {
		t.Errorf("ledger not empty after the merge: %+v", open)
	}
}

// TestBlueprintCrashBetweenCaptureAndCommit: the session ended and its
// transcript was captured, but the daemon died before the transition (run end,
// cost, next state) committed, still holding the lease. The new daemon finds the
// requirement in coding with the Run still open, adopts its lease, ingests the
// result the session left and goes on: one coder run, one session, no lost
// lease.
func TestBlueprintCrashBetweenCaptureAndCommit(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	_, a, clk, cfg := WorldTuned(t, q, func(c *app.Config) {})
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 10, "coding")
	FailTransition(t, a, "checking")
	var err error
	for i := 0; i < 10 && err == nil; i++ {
		err = BpTick(t, a, clk, true)
	}
	if err == nil || !strings.Contains(err.Error(), "daemon died here") {
		t.Fatalf("tick error %v, want the aborted commit", err)
	}
	if st := BpField(t, a, "$.state"); st != "coding" {
		t.Fatalf("state %s after the aborted commit, want coding", st)
	}
	if recs, _ := filepath.Glob(filepath.Join(cfg.Home, "bp-sessions", cfg.Project, ReqID, "*@scripted.json")); len(recs) != 1 { // the coder's record; the author keeps its own (D-273)
		t.Fatalf("session records %v, want the capture before the crash", recs)
	}
	if n, st := CoderRuns(t, a); n != 1 || st != "running:" {
		t.Fatalf("coder runs %d %q, want the one Run still open", n, st)
	}
	if len(cfg.Ledger.Open()) == 0 {
		t.Fatal("lease already given back although the commit failed")
	}
	if err := a.Close(); err != nil { // the crash
		t.Fatal(err)
	}
	cfg.Ledger = ledger.New()
	b, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	SqlExec(t, b, `DROP TRIGGER crash_window`)
	DriveBlueprint(t, b, clk, 160, "done")
	if n, st := CoderRuns(t, b); n != 1 || st != "ended:ok" {
		t.Errorf("coder runs %d %q, want the one Run ended ok (no duplicate stage)", n, st)
	}
	if q.Launches(api.RoleCoder) != 1 {
		t.Errorf("%d coder launches, want 1", q.Launches(api.RoleCoder))
	}
	if n := BpField(t, b, "$.session_ids"); n != `["R-m1-s1"]` {
		t.Errorf("session ids %s, want the one session", n)
	}
	if open := cfg.Ledger.Open(); len(open) != 0 {
		t.Errorf("ledger not empty after the merge: %+v", open)
	}
}

// TestBlueprintCrashAfterDispatchApplyFailure: the dispatch transition fails
// after the lease was taken, then the daemon dies. The failed Apply gave the
// lease back, no Run was opened, and the new daemon dispatches the requirement
// from queued as if nothing happened: one session, a clean ledger.
func TestBlueprintCrashAfterDispatchApplyFailure(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	_, a, clk, cfg := WorldTuned(t, q, func(c *app.Config) {})
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 10, "queued")
	FailTransition(t, a, "coding")
	if err := BpTick(t, a, clk, true); err == nil || !strings.Contains(err.Error(), "daemon died here") {
		t.Fatalf("tick error %v, want the aborted dispatch", err)
	}
	if open := cfg.Ledger.Open(); len(open) != 0 {
		t.Fatalf("lease kept after the failed dispatch: %+v", open)
	}
	if st := BpField(t, a, "$.state"); st != "queued" {
		t.Fatalf("state %s, want queued", st)
	}
	if n, _ := CoderRuns(t, a); n != 0 {
		t.Fatalf("%d coder runs after the failed dispatch, want 0", n)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.Ledger = ledger.New()
	b, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	SqlExec(t, b, `DROP TRIGGER crash_window`)
	DriveBlueprint(t, b, clk, 160, "done")
	if n, st := CoderRuns(t, b); n != 1 || st != "ended:ok" || q.Launches(api.RoleCoder) != 1 {
		t.Errorf("coder runs %d %q, %d launches, want one Run, one launch", n, st, q.Launches(api.RoleCoder))
	}
	if open := cfg.Ledger.Open(); len(open) != 0 {
		t.Errorf("ledger not empty after the merge: %+v", open)
	}
}
