package app

import (
	"context"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/privguard"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// fakeCleaner records what the scheduler's cleanup of a dropped requirement
// does to the forge and to the disk.
type fakeCleaner struct{ closed, deleted, removed []string }

func (f *fakeCleaner) RemoveSessionRepo(dir string) error {
	f.removed = append(f.removed, dir)
	return nil
}

func (f *fakeCleaner) PRClose(_ context.Context, reqID string, n int) error {
	f.closed = append(f.closed, reqID+"#"+strconv.Itoa(n))
	return nil
}

func (f *fakeCleaner) RefDelete(_ context.Context, reqID, branch string) error {
	f.deleted = append(f.deleted, reqID+":"+branch)
	return nil
}

// recSender records what the pump sends to the owner.
type recSender struct{ asks []ask.Ask }

func (s *recSender) SendAsk(_ context.Context, a ask.Ask, _ privguard.Checked, _ []privguard.Checked) error {
	s.asks = append(s.asks, a)
	return nil
}
func (s *recSender) SendText(context.Context, privguard.Checked) error { return nil }

// writeStream writes the stdout.log of a session whose final result is text.
func writeStream(t *testing.T, text string) string {
	t.Helper()
	dir := t.TempDir()
	line := `{"type":"result","subtype":"success","is_error":true,"result":"` + text + `","num_turns":1,"total_cost_usd":0}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "stdout.log"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func (r *healthRig) issueClasses(class string) (n int) {
	for _, e := range r.issues.Entries() {
		if e.Class == class {
			n++
		}
	}
	return n
}

func (r *healthRig) query(q string, args ...any) (out string) {
	r.t.Helper()
	err := r.stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(q, args...).Scan(&out)
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

// test:failure-fallback-multi-project (D-110): the global breaker trips on a
// model-authentication failure at once and on environment failures of two
// projects within 30 minutes, and stops dispatch for every project; a restart
// under another version clears it.
func TestFailureFallbackMultiProject(t *testing.T) {
	t.Run("auth failure trips at once and blocks both projects", ffAuthTrips)
	t.Run("env failures of two projects within 30 minutes trip it", ffEnvTrips)
}

func ffAuthTrips(t *testing.T) {
	ctx := context.Background()
	r := newHealthRig(t)
	r.submit("R-a-1")
	r.submit("R-b-1")
	if r.brk.SessionEnded("a", t.TempDir()); r.brk.Halted() {
		t.Fatal("a session without a result tripped the breaker")
	}
	r.brk.SessionEnded("a", writeStream(t, "Read 4011 lines, no 4010 left"))
	if r.brk.Halted() {
		t.Fatal("401 inside a number tripped the breaker")
	}
	r.brk.SessionEnded("a", writeStream(t, "Not logged in · Please run /login"))
	if !r.brk.Halted() || !strings.Contains(r.brk.Reason(), "Not logged in") {
		t.Fatalf("breaker not tripped by an auth failure: %q", r.brk.Reason())
	}
	r.brk.SessionEnded("b", writeStream(t, "API Error: 401 authentication_error"))
	if n := r.issueClasses(failure.ClassBreaker); n != 1 {
		t.Errorf("%d issue-log entries for the trip, want one", n)
	}
	if !r.app.holdSessions(Config{Clock: r.clk})() {
		t.Fatal("new sessions are not held while the breaker is tripped")
	}
	if h := r.app.HealthTick(ctx, io.Discard); h {
		t.Error("a health check (L0) ran while the breaker was tripped")
	}

	// A daemon of the same version keeps it; another version clears it.
	same := failure.NewBreaker(r.stores.Global, r.clk, r.issues, "v1", "c1")
	if cleared, err := same.Load(ctx); err != nil || cleared || !same.Halted() {
		t.Fatalf("restart with the same version: cleared %v, halted %v, err %v", cleared, same.Halted(), err)
	}
	other := failure.NewBreaker(r.stores.Global, r.clk, r.issues, "v2", "c1")
	if cleared, err := other.Load(ctx); err != nil || !cleared || other.Halted() {
		t.Fatalf("restart with a new version: cleared %v, halted %v, err %v", cleared, other.Halted(), err)
	}
	if again := failure.NewBreaker(r.stores.Global, r.clk, r.issues, "v1", "c1"); func() bool { c, _ := again.Load(ctx); return c || again.Halted() }() {
		t.Error("the trip is still stored after a restart cleared it")
	}

	// resume-all clears it and dispatch goes on.
	trip := failure.NewBreaker(r.stores.Global, r.clk, r.issues, "v1", "c1")
	trip.Trip("x")
	if msg, err := r.app.ResumeAll(ctx); err != nil || !strings.Contains(msg, "解除") || r.brk.Halted() {
		t.Fatalf("resume-all: %q %v halted %v", msg, err, r.brk.Halted())
	}
	if r.app.holdSessions(Config{Clock: r.clk})() {
		t.Error("new sessions are still held after resume-all")
	}
}

func ffEnvTrips(t *testing.T) {
	ctx := context.Background()
	r := newHealthRig(t)
	r.brk.EnvFailure("a")
	r.brk.EnvFailure("a")
	r.clk.Advance(time.Hour)
	if r.brk.Halted() {
		t.Fatal("one project alone tripped the breaker")
	}
	r.brk.EnvFailure("b") // a's failures are an hour old
	if r.brk.Halted() {
		t.Fatal("an environment failure of b an hour after a's tripped the breaker")
	}
	r.clk.Advance(29 * time.Minute)
	// The real hooks: a health check of project a and a step check of project b.
	ha := r.app.Projects[0].health
	ha.OnEnv = func() { r.brk.EnvFailure("a") }
	r.script.broken[r.script.head] = true
	if !r.app.HealthTick(ctx, io.Discard) {
		t.Fatal("health check did not run")
	}
	if !r.brk.Halted() || !strings.Contains(r.brk.Reason(), "a、b") {
		t.Fatalf("breaker not tripped by env failures of a and b: %q", r.brk.Reason())
	}
	if n := r.issueClasses(failure.ClassBreaker); n != 1 {
		t.Errorf("%d breaker entries, want one", n)
	}
	rt := failure.Routing{Project: "b", Issues: r.issues, OnEnv: func() { r.brk.EnvFailure("b") }}
	rt.Issue(stagecheck.Issue{Step: "R-b-1/S1", Signature: "operation not permitted"})
	if r.brk.Reason() == "" {
		t.Error("reason lost")
	}
}
