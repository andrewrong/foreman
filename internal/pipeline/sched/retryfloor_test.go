package sched

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/resource/meter"
)

// errMerge fails every merge call with err and counts the calls.
type errMerge struct {
	err   error
	calls *int
}

func (e errMerge) Run(context.Context, MergeJob) (MergeResult, error) {
	*e.calls++
	return MergeResult{}, e.err
}

// mergeFloorEnv is a scheduler with one integrate step in running(merge) whose merge call fails with err.
func mergeFloorEnv(t *testing.T, err error, calls *int) (*Scheduler, *meter.Store) {
	t.Helper()
	meters := meter.NewStore()
	feedMeters(meters, time.Unix(1_800_000_000, 0)) // the start of multiEnv's fake clock
	c := errCase{meters: meters, typ: "integrate", state: "running", stage: "merge", role: "merge",
		project: func(tp testProject, err error) Project {
			p := tp.project("a")
			p.Merge = errMerge{err, calls}
			p.Slots = Slots{REST: "github/rest", Write: "github/content-create", Merge: "local/slots/merge/a"}
			return p
		}}
	return errEnv(t, c, err), meters
}

// feedMeters gives the Gate fresh readings: REST has room and the base is green.
func feedMeters(m *meter.Store, now time.Time) {
	m.IngestGitHub("github/rest", meter.GitHubLimits{Limit: 5000, Remaining: 4900, ResetUnix: now.Add(time.Hour).Unix()}, now)
	m.IngestBaseHealth("a", true, now)
}

// test:waiting-tick-keeps-error-count (D-193): the merge step fails, then a Tick
// that only waits (the poll throttle of D-119 lets the handler skip GitHub), then
// fails again with the same error. The waiting Tick did no work, so it does not
// clear the count: the second identical error ends the Run on the infra backoff
// and gives the merge slot back, instead of the step failing every 90 s forever
// (2026-12-02, a 422 for 50 minutes).
func TestWaitingTickKeepsErrorCount(t *testing.T) {
	ctx := context.Background()
	s, _ := mergeFloorEnv(t, errors.New("github: 422 merge conflict"), new(int))
	if _, err := s.Tick(ctx); err == nil {
		t.Fatal("the first error was not reported")
	}
	if n := tickErrorsOf(t, s); n != 1 {
		t.Fatalf("tick_errors = %d after one error, want 1", n)
	}
	if _, err := s.Tick(ctx); err != nil { // within the poll interval: the handler waits
		t.Fatalf("waiting Tick: %v", err)
	}
	if n := tickErrorsOf(t, s); n != 1 {
		t.Fatalf("a Tick that only waited reset tick_errors to %d, want 1", n)
	}
	s.d.Clock.(*clock.Fake).Advance(2 * pollInterval)
	if _, err := s.Tick(ctx); err != nil {
		t.Fatalf("the second identical error was still raised: %v", err)
	}
	if st, reason := stepRowOf(t, s, "R-a-1/S1"); st != "waiting" || reason != "infra" {
		t.Fatalf("step is %s/%s, want waiting/infra", st, reason)
	}
	if n := runningRuns(t, s); n != 0 {
		t.Fatalf("%d Runs still running", n)
	}
	if l := s.peekLease("R-a-1/S1"); l != nil {
		t.Fatal("the merge slot is still held")
	}
}

// test:retry-after-infra-is-bounded (D-193): the same error with waiting Ticks in
// between, across the infra backoffs, ends in a hold for the owner after a bounded
// number of merge calls; the merge slot is free and the Run is over. The loop
// cannot restart forever across Runs.
func TestRetryAfterInfraIsBounded(t *testing.T) {
	ctx := context.Background()
	calls := 0
	s, meters := mergeFloorEnv(t, errors.New("github: 422 merge conflict"), &calls)
	for i := 0; i < 60; i++ {
		_, _ = s.Tick(ctx)
		if st, reason := stepRowOf(t, s, "R-a-1/S1"); st == "waiting" && reason == "hold" {
			break
		}
		_, _ = s.Tick(ctx) // a waiting Tick between two failing ones
		s.d.Clock.(*clock.Fake).Advance(2 * time.Hour)
		feedMeters(meters, s.d.Clock.Now())
	}
	if st, reason := stepRowOf(t, s, "R-a-1/S1"); st != "waiting" || reason != "hold" {
		t.Fatalf("step is %s/%s after %d merge calls, want waiting/hold", st, reason, calls)
	}
	if calls > 12 {
		t.Fatalf("%d merge calls before the hold, want a small bound", calls)
	}
	if l := s.peekLease("R-a-1/S1"); l != nil || runningRuns(t, s) != 0 {
		t.Fatal("the merge slot or a Run is still held")
	}
	if n := notices(t, s, "hold_notice"); n != 1 {
		t.Fatalf("%d hold notices, want exactly one", n)
	}
	var msg string
	if err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT message FROM notify_queue WHERE kind = 'hold_notice'`).Scan(&msg)
	}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"R-a-1", "422 merge conflict", "已暂停", "foreman resume"} {
		if !strings.Contains(msg, want) {
			t.Errorf("notice %q lacks %q", msg, want)
		}
	}
}
