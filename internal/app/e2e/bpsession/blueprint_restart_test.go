package bpsession

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/app/stages"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/resource/ledger"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/testkit"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// held is a daemon with one coder session alive and blocked on a gate.
type held struct {
	a        *app.App
	clk      *clock.Fake
	cfg      app.Config
	q        *ScriptQueue
	runID    string
	runDir   string
	pid      int
	pidStart string
	openGate func()
}

// holdCoder drives a blueprint requirement until its coder session is alive and
// blocked; then runs the given actions before it commits and reports ok.
func holdCoder(t *testing.T, tune func(*app.Config), then ...scripted.Action) held {
	t.Helper()
	root, err := os.MkdirTemp(testkit.ShortRoot(), "rst")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	fifo := filepath.Join(root, "gate")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	q := NewScriptQueue(t)
	script := CoderCommits("implement Sum", OkFiles())
	script.Actions = append(append([]scripted.Action{{Block: fifo}}, then...), script.Actions...)
	q.Push(api.RoleCoder, script)
	_, a, clk, cfg := WorldTuned(t, q, tune)
	InsertBlueprintReq(t, a)
	for i := 0; i < 40 && BpField(t, a, "$.state") != "coding"; i++ {
		if err := BpTick(t, a, clk, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := BpTick(t, a, clk, false); err != nil { // starts the session
		t.Fatal(err)
	}
	// Returns once the session has the gate open: it is alive and blocked.
	gate, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { gate.Close() })
	h := held{a: a, clk: clk, cfg: cfg, q: q, openGate: func() {
		if _, err := gate.Write([]byte{1}); err != nil {
			t.Fatal(err)
		}
	}}
	Query(t, a, `SELECT id, dir, pid, pid_start FROM runs WHERE role = 'coder' AND status = 'running'`, &h.runID, &h.runDir, &h.pid, &h.pidStart)
	t.Cleanup(func() { _, _ = launch.KillRun(h.runDir) })
	return h
}

// restart replaces the daemon on the same home, as keeper's switch does; down
// runs while no daemon is up.
func (h held) restart(t *testing.T, down ...func()) *app.App {
	t.Helper()
	if err := h.a.Close(); err != nil {
		t.Fatal(err)
	}
	for _, f := range down {
		f()
	}
	cfg := h.cfg
	cfg.Ledger = ledger.New()
	b, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

func (h held) run(t *testing.T, a *app.App) (status, outcome, note, usage string) {
	t.Helper()
	Query(t, a, `SELECT status, COALESCE(outcome, ''), COALESCE(note, ''), COALESCE(usage, '') FROM runs WHERE id = '`+h.runID+`'`, &status, &outcome, &note, &usage)
	return
}

// TestBlueprintSessionSurvivesRestart (D-680): a drain is ready at once beside
// a live coder session and never kills it; the daemon that replaces this one
// collects the same run with its own result and cost.
func TestBlueprintSessionSurvivesRestart(t *testing.T) {
	t.Parallel()
	h := holdCoder(t, func(*app.Config) {})
	hooks := h.a.LifecycleHooks(h.cfg.Clock)
	hooks.Drain(time.Hour)
	if st := hooks.State(); !st.Ready || len(st.WaitingOn) != 0 {
		t.Fatalf("a live session held the drain: %+v", st)
	}
	h.clk.Advance(app.DrainGrace)
	hooks.State()
	if !stages.ProcAlive(h.pid, h.pidStart) {
		t.Fatal("the drain killed the session")
	}

	b := h.restart(t)
	if err := BpTick(t, b, h.clk, false); err != nil { // adopts it
		t.Fatal(err)
	}
	if st, _, _, _ := h.run(t, b); st != "running" || !stages.ProcAlive(h.pid, h.pidStart) {
		t.Fatalf("the adopted run is %q", st)
	}
	h.openGate()
	h.a.Sched.WaitSessions() // the old daemon's handle: waits for the real exit
	DriveBlueprint(t, b, h.clk, 200, "done")
	status, outcome, note, usage := h.run(t, b)
	if status != "ended" || outcome != "ok" {
		t.Errorf("run ended %q outcome %q note %q, want the session's own ok", status, outcome, note)
	}
	if !strings.Contains(usage, `"input_tokens":100`) {
		t.Errorf("usage %q lacks the session's tokens", usage)
	}
	if n := h.q.Launches(api.RoleCoder); n != 1 {
		t.Errorf("%d coder launches, want only the adopted one", n)
	}
}

// TestBlueprintSessionEndedWhileDaemonDownIsCollected (D-680): a session that
// finishes between the two daemons is collected with its own result and cost,
// though nobody saw its exit status.
func TestBlueprintSessionEndedWhileDaemonDownIsCollected(t *testing.T) {
	t.Parallel()
	h := holdCoder(t, func(*app.Config) {})
	b := h.restart(t, func() {
		h.openGate()
		h.a.Sched.WaitSessions() // the real exit
	})
	if stages.ProcAlive(h.pid, h.pidStart) {
		t.Fatal("the session is still alive")
	}
	DriveBlueprint(t, b, h.clk, 200, "done")
	status, outcome, note, usage := h.run(t, b)
	if status != "ended" || outcome != "ok" || !strings.Contains(usage, `"input_tokens":100`) {
		t.Errorf("run ended %q outcome %q note %q usage %q, want the session's own ok", status, outcome, note, usage)
	}
	if n := h.q.Launches(api.RoleCoder); n != 1 {
		t.Errorf("%d coder launches, want one", n)
	}
}

// TestBlueprintAdoptedSessionKeepsDeadline (D-680): the timeout of an adopted
// session counts from its original start.
func TestBlueprintAdoptedSessionKeepsDeadline(t *testing.T) {
	t.Parallel()
	h := holdCoder(t, func(c *app.Config) { c.SessionTimeout = time.Hour })
	h.clk.Advance(50 * time.Minute)
	b := h.restart(t)
	if err := BpTick(t, b, h.clk, false); err != nil {
		t.Fatal(err)
	}
	if st, _, _, _ := h.run(t, b); st != "running" {
		t.Fatalf("run %q before its deadline", st)
	}
	h.clk.Advance(10 * time.Minute)
	if err := BpTick(t, b, h.clk, false); err != nil {
		t.Fatal(err)
	}
	h.a.Sched.WaitSessions()
	if _, outcome, note, _ := h.run(t, b); outcome != "infra" || !strings.HasPrefix(note, "timeout: ") {
		t.Errorf("outcome %q note %q, want the session timed out", outcome, note)
	}
}

// TestBlueprintAdoptedSessionStopsOnCancel (D-680): the owner's cancel still
// kills a session the daemon adopted.
func TestBlueprintAdoptedSessionStopsOnCancel(t *testing.T) {
	t.Parallel()
	h := holdCoder(t, func(*app.Config) {})
	b := h.restart(t)
	if err := BpTick(t, b, h.clk, false); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Cancel(context.Background(), "R-m1"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := BpTick(t, b, h.clk, false); err != nil {
			t.Fatal(err)
		}
	}
	h.a.Sched.WaitSessions()
	if st, _, _, _ := h.run(t, b); st != "killed" {
		t.Errorf("run %q after cancel, want killed", st)
	}
}

// TestBlueprintAdoptedSessionCpuWatched (D-680): the daemon that adopts a
// session puts the CPU watchdog on it again; a runaway child is killed and the
// session goes on.
func TestBlueprintAdoptedSessionCpuWatched(t *testing.T) {
	t.Parallel()
	spin := scripted.Action{Git: []string{"-c", `alias.spin=!sh -c "while :; do :; done"; true`, "spin"}}
	// The session stops again after the kill: a finished run's directory, and
	// the trace in it, can be removed within the very tick the kill lands in.
	after := filepath.Join(t.TempDir(), "after")
	if err := syscall.Mkfifo(after, 0o600); err != nil {
		t.Fatal(err)
	}
	h := holdCoder(t, func(c *app.Config) {
		c.SessionTimeout = 1000 * time.Hour
		c.SessionLimits = launch.Limits{CPUPercent: 5, CPUAfter: time.Minute}
	}, spin, scripted.Action{Block: after})
	b := h.restart(t)
	h.openGate() // the child starts spinning under the new daemon
	trace := filepath.Join(h.runDir, launch.WatchLog)
	for i := 0; i < 1500; i++ {
		if _, err := os.Stat(trace); err == nil {
			break
		}
		if err := BpTick(t, b, h.clk, false); err != nil {
			t.Fatal(err)
		}
	}
	line, err := os.ReadFile(trace)
	if err != nil || !strings.Contains(string(line), "cpu watchdog: killed pid") {
		t.Fatalf("no watchdog kill on the adopted session: %q %v", line, err)
	}
	gate, err := os.OpenFile(after, os.O_WRONLY, 0) // the session outlived the kill
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Close()
	if _, err := gate.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	h.a.Sched.WaitSessions()
	DriveBlueprint(t, b, h.clk, 200, "done")
	if _, outcome, note, _ := h.run(t, b); outcome != "ok" {
		t.Errorf("outcome %q note %q", outcome, note)
	}
}
