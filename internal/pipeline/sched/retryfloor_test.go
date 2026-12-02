package sched

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"syscall"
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

// httpErr is a handler error with an HTTP status, like the forge errors.
type httpErr struct {
	status int
	msg    string
}

func (e httpErr) Error() string   { return fmt.Sprintf("github: %d %s", e.status, e.msg) }
func (e httpErr) HTTPStatus() int { return e.status }

// detErrorsOf is the persisted det_errors counter of the step (D-193).
func detErrorsOf(t *testing.T, s *Scheduler) int {
	t.Helper()
	var n int
	if err := s.d.DB.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT COALESCE(json_extract(counters, '$.det_errors'), 0) FROM steps WHERE id = 'R-a-1/S1'`).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// test:waiting-tick-keeps-error-count (D-193): the merge step fails with a deterministic
// error, then a Tick that only waits (the poll throttle of D-119 lets the handler skip
// GitHub), then fails again with the same error. The waiting Tick did no work, so it does
// not clear the count: the second identical error stops the step in a hold, gives the merge
// slot back and tells the owner once, instead of failing every 90 s forever (2026-12-02, a
// 422 for 50 minutes).
func TestWaitingTickKeepsErrorCount(t *testing.T) {
	ctx := context.Background()
	s, _ := mergeFloorEnv(t, httpErr{422, "Validation Failed"}, new(int))
	if _, err := s.Tick(ctx); err == nil {
		t.Fatal("the first error was not reported")
	}
	if n := detErrorsOf(t, s); n != 1 {
		t.Fatalf("det_errors = %d after one error, want 1", n)
	}
	if l := s.peekLease("R-a-1/S1"); l != nil {
		t.Fatal("the merge slot is held while the step waits for its next try")
	}
	if _, err := s.Tick(ctx); err != nil { // within the poll interval: the handler waits
		t.Fatalf("waiting Tick: %v", err)
	}
	if n := detErrorsOf(t, s); n != 1 {
		t.Fatalf("a Tick that only waited reset det_errors to %d, want 1", n)
	}
	s.d.Clock.(*clock.Fake).Advance(2 * pollInterval)
	if _, err := s.Tick(ctx); err != nil {
		t.Fatalf("the second identical error was still raised: %v", err)
	}
	if st, reason := stepRowOf(t, s, "R-a-1/S1"); st != "waiting" || reason != "hold" {
		t.Fatalf("step is %s/%s, want waiting/hold", st, reason)
	}
	if n := runningRuns(t, s); n != 0 {
		t.Fatalf("%d Runs still running", n)
	}
	if l := s.peekLease("R-a-1/S1"); l != nil {
		t.Fatal("the merge slot is still held")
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
	for _, want := range []string{"R-a-1", "422", "已暂停", "foreman resume", "2 次"} {
		if !strings.Contains(msg, want) {
			t.Errorf("notice %q lacks %q", msg, want)
		}
	}
}

// test:retry-after-infra-is-bounded (D-193): a transient error repeated across the infra
// backoffs is not counted by the deterministic cap, but each failing call gives the merge slot
// back, and the backoff cap (H7) still ends it in one hold notice after a bounded number of
// merge calls.
func TestRetryAfterInfraIsBounded(t *testing.T) {
	ctx := context.Background()
	calls := 0
	s, meters := mergeFloorEnv(t, errors.New("read tcp: connection reset by peer"), &calls)
	for i := 0; i < 60; i++ {
		_, _ = s.Tick(ctx)
		if l := s.peekLease("R-a-1/S1"); l != nil {
			t.Fatal("the merge slot is held after a failed merge call")
		}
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
	if n := detErrorsOf(t, s); n != 0 {
		t.Fatalf("a transient error counted det_errors = %d", n)
	}
	if runningRuns(t, s) != 0 {
		t.Fatal("a Run is still running")
	}
	if n := notices(t, s, "hold_notice"); n != 1 {
		t.Fatalf("%d hold notices, want exactly one", n)
	}
}

// test:error-class-through-reconcile (D-193): the same merge step with a 502, a 429, a
// connection reset and a 422 that is not a merge conflict. The first three are transient: not
// counted by det_errors, the slot is free after each call, the second identical error is the
// infra backoff. The 422 is deterministic: the second identical error is a hold.
func TestErrorClassThroughReconcile(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		det       bool
		wantAfter string // step state/reason after the second identical error
	}{
		{"bad gateway", httpErr{502, "Bad Gateway"}, false, "waiting/infra"},
		{"rate limited", httpErr{429, "slow down"}, false, "waiting/infra"},
		{"connection reset", errors.New("read tcp: connection reset by peer"), false, "waiting/infra"},
		{"unprocessable", httpErr{422, "Validation Failed"}, true, "waiting/hold"},
	}
	type extra struct {
		name string
		err  error
		det  bool
	}
	for _, x := range []extra{
		{"remote unreadable", errors.New("fatal: Could not read from remote repository."), false},
		{"resolve host", errors.New("fatal: unable to access 'https://example.test/r.git/': Could not resolve host: example.test"), false},
		{"failed connect", errors.New("fatal: unable to access 'https://example.test/r.git/': Failed to connect to example.test port 443"), false},
		{"early eof", errors.New("fatal: early EOF"), false},
		{"hung up", errors.New("fatal: the remote end hung up unexpectedly"), false},
		{"http 502 text", errors.New("fatal: unable to access 'https://example.test/r.git/': The requested URL returned error: 502"), false},
		{"http 429 text", errors.New("fatal: unable to access 'https://example.test/r.git/': The requested URL returned error: 429"), false},
		{"403 rate limit text", errors.New("remote: API rate limit exceeded; The requested URL returned error: 403"), false},
		{"plain eof", fmt.Errorf("read response: %w", io.EOF), false},
		{"eof text", errors.New("Post \"https://example.test/x\": EOF"), false},
		{"sqlite busy", errors.New("insert event: database is locked (5) (SQLITE_BUSY)"), false},
		{"deadline text", errors.New("run: context deadline exceeded"), false},
		{"signal killed", errors.New("fetch: signal: killed"), false},
		{"disk full", fmt.Errorf("write pack: %w", syscall.ENOSPC), false},
		{"disk full text", errors.New("write: no space left on device"), false},
		{"exec start failure", &exec.Error{Name: "tool", Err: syscall.ENOMEM}, false},
		{"too many files", fmt.Errorf("open: %w", syscall.EMFILE), false},
		{"resource exhausted", errors.New("fork/exec: resource exhausted"), false},
		{"sandbox launch", errors.New("launch: launcher did not record pid.json (err <nil>)"), false},
		{"model overloaded", errors.New("harness: 529 overloaded_error: Overloaded"), false},
		{"auth 403 text", errors.New("fatal: unable to access 'https://example.test/r.git/': The requested URL returned error: 403"), true},
		{"missing repo 404 text", errors.New("fatal: unable to access 'https://example.test/r.git/': The requested URL returned error: 404"), true},
		{"ssh denied", errors.New("host: Permission denied (publickey).\nfatal: Could not read from remote repository."), true},
		{"operation not permitted", fmt.Errorf("chmod: %w", syscall.EPERM), true},
		{"missing binary", &exec.Error{Name: "tool", Err: exec.ErrNotFound}, true},
	} {
		after := "waiting/infra"
		if x.det {
			after = "waiting/hold"
		}
		cases = append(cases, struct {
			name      string
			err       error
			det       bool
			wantAfter string
		}{x.name, x.err, x.det, after})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			s, meters := mergeFloorEnv(t, c.err, new(int))
			if _, err := s.Tick(ctx); err == nil {
				t.Fatal("the first error was not reported")
			}
			want := 0
			if c.det {
				want = 1
			}
			if n := detErrorsOf(t, s); n != want {
				t.Fatalf("det_errors = %d after one error, want %d", n, want)
			}
			if l := s.peekLease("R-a-1/S1"); l != nil {
				t.Fatal("the merge slot is held after the failed call")
			}
			s.d.Clock.(*clock.Fake).Advance(2 * pollInterval)
			feedMeters(meters, s.d.Clock.Now())
			if _, err := s.Tick(ctx); err != nil {
				t.Fatalf("second Tick: %v", err)
			}
			st, reason := stepRowOf(t, s, "R-a-1/S1")
			if got := st + "/" + reason; got != c.wantAfter {
				t.Fatalf("step is %s after the second error, want %s", got, c.wantAfter)
			}
			if l := s.peekLease("R-a-1/S1"); l != nil {
				t.Fatal("the merge slot is held after the step stopped")
			}
		})
	}
}
