package bpsession

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/resource/ledger"
	"github.com/andrewrong/foreman/internal/testkit"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
)

// TestBlueprintDrainKilledSessionResumes (D-658): a coder session still alive
// when the drain grace passes is killed with a log line, the daemon is replaced,
// and the new one records the run as interrupted by the drain and continues the
// session without counting an infra failure.
func TestBlueprintDrainKilledSessionResumes(t *testing.T) {
	t.Parallel()
	root, err := os.MkdirTemp(testkit.ShortRoot(), "drk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	fifo := filepath.Join(root, "gate")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, OutOfTurns(3, scripted.Action{Block: fifo}))
	q.Push(api.RoleCoder, Resumed(CoderCommits("implement Sum", OkFiles())))
	logs := &LockedBuf{}
	_, a, clk, cfg := WorldTuned(t, q, func(c *app.Config) {
		c.SessionMaxTurns = 50
		c.Log = slog.New(slog.NewTextHandler(logs, nil))
	})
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
	defer gate.Close()
	var runID string
	Query(t, a, `SELECT id FROM runs WHERE role = 'coder' AND status = 'running'`, &runID)

	hooks := a.LifecycleHooks(cfg.Clock)
	hooks.Drain(time.Hour)
	info := hooks.State()
	shown := client.Render(server.Status{Drain: &info}, time.UTC)
	for _, want := range []string{"最多再跑约 10 分钟", "超时会被结束", "自动续跑"} {
		if !strings.Contains(shown, want) {
			t.Errorf("status during the drain lacks %q:\n%s", want, shown)
		}
	}
	// A step without a process (merge here) is logged too, and not marked.
	SqlExec(t, a, `INSERT INTO runs (id, req_id, role, status, spec_version, dir, config_rev, started_at) VALUES ('m9', 'R-m1', 'merge', 'running', 1, '', 1, '2027-01-01T00:00:00.000000000Z')`)
	clk.Advance(app.DrainGrace)
	hooks.State() // past the grace: the session is killed
	var st, mark string
	Query(t, a, `SELECT status, COALESCE(note, '') FROM runs WHERE id = 'm9'`, &st, &mark)
	if st != "pending" || mark != "" || !strings.Contains(logs.String(), "run=m9 req=R-m1 role=merge waited=10m0s") {
		t.Errorf("in-process Run %s, note %q, log:\n%s", st, mark, logs.String())
	}
	if err := a.Close(); err != nil { // the daemon is replaced before it collects the run
		t.Fatal(err)
	}
	line := ""
	for _, l := range strings.Split(logs.String(), "\n") {
		if strings.Contains(l, "drain: session stopped") {
			line = l
		}
	}
	for _, want := range []string{"run=" + runID, "req=R-m1", "role=coder", "waited=10m0s", "deploy/restart drain"} {
		if !strings.Contains(line, want) {
			t.Errorf("kill log line lacks %q: %q\n%s", want, line, logs.String())
		}
	}

	cfg.Ledger = ledger.New()
	b, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	var seq []string
	track := TrackStates(t, b, &seq)
	counted := ""
	DriveBlueprint(t, b, clk, 200, "done", track, func() {
		if n := BpField(t, b, "$.counters.infra"); n != "" && n != "0" {
			counted = n
		}
	})
	if counted != "" || strings.Contains(strings.Join(seq, " "), "waiting") {
		t.Errorf("infra count %q, states %v: the drain kill must not count or back off", counted, seq)
	}
	var outcome, note string
	Query(t, b, `SELECT outcome, note FROM runs WHERE id = '`+runID+`'`, &outcome, &note)
	if outcome != "infra" || !strings.HasPrefix(note, "drain: ") {
		t.Errorf("killed run ended %q with note %q, want infra with a drain note", outcome, note)
	}
	if n := q.Launches(api.RoleCoder); n != 2 {
		t.Errorf("%d coder launches, want the killed one and its resume", n)
	}
}
