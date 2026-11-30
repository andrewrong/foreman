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

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/pipeline/state"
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

func (r *healthRig) holdAsk(req, hitem string) {
	r.t.Helper()
	_, err := r.app.Engine.TransitionReq(context.Background(), r.stores.Work, req, state.Event{Name: "owner_trigger",
		Subject: req + "/S1", Ask: &state.AskContent{HItem: hitem, What: hitem + " needs a decision"}})
	if err != nil {
		r.t.Fatal(err)
	}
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
// under another version clears it; H5/H7 holds go to the development session
// and not to the owner's chat, and resume and cancel answer them.
func TestFailureFallbackMultiProject(t *testing.T) {
	t.Run("auth failure trips at once and blocks both projects", ffAuthTrips)
	t.Run("env failures of two projects within 30 minutes trip it", ffEnvTrips)
	t.Run("technical holds go to the development session", ffDevHolds)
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
	r.tick()
	if r.a.starts != 0 || r.b.starts != 0 || r.stepState("R-a-1/S1") != "queued" || r.stepState("R-b-1/S1") != "queued" {
		t.Fatalf("dispatch while tripped: a %d, b %d sessions", r.a.starts, r.b.starts)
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
	r.tick()
	if r.a.starts != 1 || r.b.starts != 1 {
		t.Errorf("after resume-all: a %d, b %d sessions, want one each", r.a.starts, r.b.starts)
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

func ffDevHolds(t *testing.T) {
	ctx := context.Background()
	r := newHealthRig(t)
	r.submit("R-a-1")
	r.submit("R-b-1")
	r.submit("R-a-2")
	r.tick()
	r.holdAsk("R-a-1", "H7")
	r.holdAsk("R-b-1", "H1")

	var out recSender
	pump := &ask.Pump{Store: ask.Store{DB: r.stores.Work, Clock: r.clk}, Out: &out, Check: ownerTextChecker(t.TempDir()), Clock: r.clk}
	if _, err := pump.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if len(out.asks) != 1 || out.asks[0].HItem != "H1" {
		t.Fatalf("pump sent %+v, want only the H1 ask", out.asks)
	}
	r.app.recordDevHolds(ctx)
	r.app.recordDevHolds(ctx)
	if n := r.issueClasses(failure.ClassHold); n != 1 {
		t.Fatalf("%d hold entries, want one for the H7 ask", n)
	}
	if lines := r.app.IssueLines(); len(lines) != 0 {
		t.Errorf("a hold entry showed as an environment issue: %q", lines)
	}

	st, err := server.Collect(ctx, r.stores.Work, r.clk.Now(), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	text := client.Render(st, time.UTC)
	if !strings.Contains(text, "等待开发会话（2）") {
		t.Errorf("status lacks the development-session section:\n%s", text)
	}
	dev, owner := 0, 0
	for _, w := range st.Waiting {
		if w.Dev {
			dev++
		} else {
			owner++
		}
	}
	if dev != 2 || owner != 2 { // the H7 ask and its hold; the H1 ask and its hold
		t.Errorf("waiting split dev %d / owner %d: %+v", dev, owner, st.Waiting)
	}

	// resume answers the ask like a tap on it.
	if _, err := r.app.Resume(ctx, "R-a-1"); err != nil {
		t.Fatal(err)
	}
	if got := r.query(`SELECT status || ':' || answer FROM asks WHERE req_id = 'R-a-1'`); got != "answered:resume" {
		t.Errorf("ask after resume: %s", got)
	}
	if got := r.query(`SELECT hold FROM requirements WHERE id = 'R-a-1'`); got != "none" {
		t.Errorf("hold after resume %q", got)
	}
	if _, err := r.app.Resume(ctx, "R-a-1"); err == nil {
		t.Error("resume of a requirement without an open ask succeeded")
	}
	// An H6 ask offers no resume: the command says so instead of guessing.
	r.holdAsk("R-a-2", "H6")
	if _, err := r.app.Resume(ctx, "R-a-2"); err == nil {
		t.Error("resume answered an ask that has no resume option")
	}

	// cancel answers drop; the next scheduler pass closes the PR and deletes the remote branch.
	r.holdAsk("R-a-1", "H7")
	exec := func(q string, args ...any) {
		if err := r.stores.Work.Write(ctx, func(tx *sql.Tx) error { _, e := tx.Exec(q, args...); return e }); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO pull_requests (req_id, number, head_branch, head_sha, state) VALUES ('R-a-1', 7, 'br', 'abc', 'open')`)
	msg, err := r.app.Cancel(ctx, "R-a-1")
	if err != nil {
		t.Fatal(err)
	}
	if got := r.query(`SELECT status || ':' || answer FROM asks WHERE req_id = 'R-a-1' ORDER BY sent_at DESC, id DESC LIMIT 1`); got != "answered:drop" {
		t.Errorf("ask after cancel: %s (%s)", got, msg)
	}
	if got := r.query(`SELECT state FROM steps WHERE id = 'R-a-1/S1'`); got != "dropped" {
		t.Errorf("step after cancel: %s", got)
	}
	r.tick() // the scheduler's reconciler row for dropped requirements
	if len(r.clean.closed) != 1 || r.clean.closed[0] != "R-a-1#7" || len(r.clean.deleted) != 1 {
		t.Errorf("remote cleanup: closed %v, deleted %v", r.clean.closed, r.clean.deleted)
	}
	if _, err := r.app.Cancel(ctx, "R-a-1"); err == nil {
		t.Error("cancel of an ended requirement succeeded")
	}
	// cancel of an H6 ask (no drop option) and of a requirement with no ask
	// both use the owner's terminate path.
	if _, err := r.app.Cancel(ctx, "R-a-2"); err != nil {
		t.Fatal(err)
	}
	if got := r.query(`SELECT state FROM steps WHERE id = 'R-a-2/S1'`); got != "dropped" {
		t.Errorf("step of the H6-held requirement after cancel: %s", got)
	}
	r.submit("R-b-2")
	r.tick()
	if _, err := r.app.Cancel(ctx, "R-b-2"); err != nil {
		t.Fatal(err)
	}
	if got := r.query(`SELECT state FROM steps WHERE id = 'R-b-2/S1'`); got != "dropped" {
		t.Errorf("step of the requirement without an ask after cancel: %s", got)
	}
}

// test:resume-leaves-infra-backoff (D-151): foreman resume on a requirement
// with no open ask retries its steps that wait on the infra backoff at once.
func TestResumeLeavesInfraBackoff(t *testing.T) {
	ctx := context.Background()
	r := newHealthRig(t)
	r.submit("R-a-1")
	r.tick()
	eng := state.NewEngine(r.clk, state.Config{})
	for _, id := range strings.Fields(r.query(`SELECT group_concat(id, ' ') FROM steps WHERE req_id = 'R-a-1'`)) {
		if _, err := eng.Transition(ctx, r.stores.Work, id, state.Event{Name: "infra", Detail: "net down"}); err != nil {
			t.Fatal(err)
		}
	}
	if got := r.query(`SELECT DISTINCT state || '/' || reason FROM steps WHERE req_id = 'R-a-1'`); got != "waiting/infra" {
		t.Fatalf("setup: step is %q, want waiting/infra", got)
	}
	if _, err := r.app.Resume(ctx, "R-a-1"); err != nil {
		t.Fatal(err)
	}
	if got := r.query(`SELECT DISTINCT state FROM steps WHERE req_id = 'R-a-1'`); got != "queued" {
		t.Errorf("step state after resume = %q, want queued (not waiting out the backoff)", got)
	}
}
