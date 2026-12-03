package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
)

// runNote is the note of the runs of role that ended with outcome.
func runNote(t *testing.T, a *app.App, role, outcome string) (note string, n int) {
	t.Helper()
	Query(t, a, `SELECT count(*), COALESCE(max(note), '') FROM runs WHERE req_id = 'R-m1' AND role = '`+role+`' AND outcome = '`+outcome+`'`, &n, &note)
	return
}

// TestBlueprintInfraHandlerErrorsKeepReason: the author run that ends as infra
// because its stage handler failed three times in a row keeps the category and
// the handler's error in runs.note (D-277).
func TestBlueprintInfraHandlerErrorsKeepReason(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	lg := &lockedBuf{}
	f, a, clk, _ := worldTuned(t, q, func(c *app.Config) { c.Log = slog.New(slog.NewTextHandler(lg, nil)) })
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 10, "test_planning")
	gone := f.Remote + ".away"
	if err := os.Rename(f.Remote, gone); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		clk.Advance(5 * time.Second)
		_, _ = a.Sched.Tick(context.Background())
	}
	note, n := runNote(t, a, "author", "infra")
	if n != 1 || !strings.HasPrefix(note, "other: handler error (3 in a row): ") || len(note) < 40 {
		t.Errorf("author infra runs %d, note %q, want the kind and the handler's error", n, note)
	}
	if c := bpField(t, a, "$.counters.infra"); c != "1" {
		t.Errorf("infra count %q, an other-kind failure keeps counting", c)
	}
	// D-277 4: this run has no session directory, so the log line is the only
	// trace of its end besides the note; the line itself is the spec'd effect.
	if l := lg.String(); !strings.Contains(l, "run end") || !strings.Contains(l, "kind=other") || !strings.Contains(l, "handler error") {
		t.Errorf("no infra run-end log line for the handler-error run: %s", l)
	}
	if err := os.Rename(gone, f.Remote); err != nil {
		t.Fatal(err)
	}
}

// TestBlueprintInfraLostTranscriptKeepsReason: a resume that finds no
// transcript ends the run as infra with that reason in the note.
func TestBlueprintInfraLostTranscriptKeepsReason(t *testing.T) {
	t.Parallel()
	one := 1
	lost := scripted.Script{NeedResume: true, Actions: []scripted.Action{
		{Emit: json.RawMessage(`{"type":"result","subtype":"error_during_execution","is_error":true,"num_turns":0,"errors":["No conversation found with session ID: gone"]}`)},
		{Exit: &one}}}
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, outOfTurns(60))
	q.Push(api.RoleCoder, lost)
	fresh := CoderCommits("implement Sum", OkFiles())
	fresh.NeedFresh = true
	q.Push(api.RoleCoder, fresh)
	_, a, clk, _ := worldWith(t, q, 50)
	insertBlueprintReq(t, a)
	var note string
	var n int
	for i := 0; i < 400 && n == 0; i++ { // stop at the moment the lost run ended, before a success clears counters
		_ = bpTick(t, a, clk, true)
		note, n = runNote(t, a, "coder", "infra")
	}
	if n != 1 || !strings.HasPrefix(note, "transcript_lost: ") || !strings.Contains(note, "no conversation found") {
		t.Fatalf("coder infra runs %d, note %q, want the transcript_lost kind and reason", n, note)
	}
	if st := bpField(t, a, "$.state"); st != "coding" {
		t.Errorf("state %q right after the lost transcript, want coding (a rerun, no wait)", st)
	}
	for _, c := range []string{"infra", "bad_result"} {
		if v := bpField(t, a, "$.counters."+c); v != "" && v != "0" {
			t.Errorf("counter %s = %s, a lost transcript is rerun fresh without a count (D-277)", c, v)
		}
	}
	driveBlueprint(t, a, clk, 400, "done")
}

// TestBlueprintInfraCrashedSessionKeepsReason: a coder that dies with no result
// ends as infra; the session's exit reason (D-200) reaches runs.note, and the
// log line of the end carries it too.
func TestBlueprintInfraCrashedSessionKeepsReason(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, crashed(3, 0.5))
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	_, a, clk, _ := worldWith(t, q, 0)
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 160, "done")
	note, n := runNote(t, a, "coder", "infra")
	if n != 1 || !strings.HasPrefix(note, "crash: ") || !strings.Contains(note, "exit") {
		t.Fatalf("coder infra runs %d, note %q, want the crash kind and the session's exit reason", n, note)
	}
}

// TestBlueprintInfraMaxTurnsKind: a coder that hits the turn cap and exits
// non-zero is recorded as max_turns, not as a crash, and keeps its machine
// handling (no infra count, D-251) (D-277).
func TestBlueprintInfraMaxTurnsKind(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, crashed(61, 0.5))
	q.Push(api.RoleCoder, resumed(CoderCommits("implement Sum", OkFiles())))
	_, a, clk, _ := worldWith(t, q, 60)
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 160, "done")
	note, n := runNote(t, a, "coder", "infra")
	if n != 1 || !strings.HasPrefix(note, "max_turns: ") {
		t.Errorf("coder infra runs %d, note %q, want the max_turns kind", n, note)
	}
	if v := bpField(t, a, "$.counters.infra"); v != "" && v != "0" {
		t.Errorf("infra count %s, max_turns must not count as infra", v)
	}
}

// TestBlueprintInfraQuotaCreditPauses: a session that ends on an exhausted
// credit balance is the quota kind: dispatch pauses (D-173), the Run goes back
// to pending with its lease, nothing counts against the requirement, the run
// note and the log name the kind and the CLI's words, and after the pause the
// requirement finishes (D-277).
func TestBlueprintInfraQuotaCreditPauses(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, scripted.Script{Actions: []scripted.Action{
		{Finish: &scripted.Finish{Turns: 1, IsError: true, Text: "Your credit balance is too low to access the API"}}}})
	q.Push(api.RoleCoder, CoderCommits("after the credit", OkFiles()))
	_, a, clk, cfg := worldTuned(t, q, func(c *app.Config) {
		c.Run = schema.Run{QuotaFallback: schema.Duration(30 * time.Minute), QuotaScarceFor: schema.Duration(time.Hour)}
	})
	insertBlueprintReq(t, a)
	for i := 0; i < 20 && q.Launches(api.RoleCoder) == 0; i++ {
		if err := bpTick(t, a, clk, true); err != nil {
			t.Fatal(err)
		}
	}
	_ = bpTick(t, a, clk, true)
	if n, st := coderRuns(t, a); n != 1 || st != "pending:" || len(cfg.Ledger.Open()) == 0 {
		t.Fatalf("after the credit error: coder runs %d %q, open leases %d; want the Run pending and the lease kept", n, st, len(cfg.Ledger.Open()))
	}
	if st, v := bpField(t, a, "$.state"), bpField(t, a, "$.counters.infra"); st != "coding" || (v != "" && v != "0") {
		t.Errorf("state %q infra count %q during the pause, want coding and no count", st, v)
	}
	var note string
	Query(t, a, `SELECT COALESCE(note, '') FROM runs WHERE req_id = 'R-m1' AND role = 'coder'`, &note)
	if !strings.HasPrefix(note, "quota: ") || !strings.Contains(note, "credit balance") {
		t.Errorf("run note %q, want the quota kind and the CLI's words", note)
	}
	clk.Advance(40 * time.Minute)
	driveBlueprint(t, a, clk, 160, "done")
	for _, c := range []string{"infra", "bad_result", "silent"} {
		if v := bpField(t, a, "$.counters."+c); v != "" && v != "0" {
			t.Errorf("counter %s = %s, a quota pause must not count", c, v)
		}
	}
}

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }
