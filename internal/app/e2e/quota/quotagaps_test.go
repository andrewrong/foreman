package quota

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/testkit"
)

type quotaRig struct {
	f    *Fixture
	clk  *clock.Fake
	a    *app.App
	sock string
	ctx  context.Context
	mu   sync.Mutex
	logs []string
}

func (r *quotaRig) logf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.logs = append(r.logs, fmt.Sprintf(format, args...))
}

func (r *quotaRig) logged(sub string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, l := range r.logs {
		if strings.Contains(l, sub) {
			n++
		}
	}
	return n
}

// newQuotaRig serves the real quota endpoint of a composed app over a socket.
func newQuotaRig(t *testing.T) *quotaRig {
	t.Helper()
	f := NewFixture(t)
	r := &quotaRig{f: f, clk: clock.NewFake(time.Unix(1_800_000_000, 0))}
	r.a = composeQuota(t, f, r.clk)
	home, _ := os.MkdirTemp(testkit.ShortRoot(), "fmq")
	t.Cleanup(func() { os.RemoveAll(home) })
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.ctx = ctx
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(ctx, ln, server.Source{Quota: r.a.QuotaHook(r.clk, r.logf), Logf: r.logf}.Handler())
	}()
	t.Cleanup(func() { cancel(); <-done })
	r.sock = server.SocketPath(home)
	return r
}

func (r *quotaRig) windows(a *app.App) map[string]server.QuotaWindow {
	out := map[string]server.QuotaWindow{}
	for _, w := range a.ResourceStatus(context.Background()).Quota.Windows {
		out[w.Window] = w
	}
	return out
}

// test:quota-source-recorded (D-527 1): the window that sent a reading is kept
// with it, shown by the status API and still there after a restart.
func TestQuotaSourceRecorded(t *testing.T) {
	t.Parallel()
	r := newQuotaRig(t)
	reset := r.clk.Now().Add(time.Hour).Unix()
	if err := client.Quota(r.ctx, r.sock, server.QuotaCommand{Harness: "claude", Source: "p1-req",
		Windows: []server.QuotaReading{{Window: "5h", UsedPct: 40, ResetsAt: reset}}}); err != nil {
		t.Fatal(err)
	}
	if w := r.windows(r.a)["5h"]; w.Source != "p1-req" {
		t.Fatalf("5h source = %q, want p1-req", w.Source)
	}
	if err := r.a.Close(); err != nil {
		t.Fatal(err)
	}
	if w := r.windows(composeQuota(t, r.f, r.clk))["5h"]; w.Source != "p1-req" {
		t.Fatalf("after restart 5h source = %q, want p1-req", w.Source)
	}
}

// test:quota-unknown-window-skipped (D-527 2): a window name the daemon does
// not know is skipped and logged with its source; the batch's other windows
// are still accepted.
func TestQuotaUnknownWindowSkipped(t *testing.T) {
	t.Parallel()
	r := newQuotaRig(t)
	reset := r.clk.Now().Add(time.Hour).Unix()
	err := client.Quota(r.ctx, r.sock, server.QuotaCommand{Harness: "claude", Source: "p2-req", Windows: []server.QuotaReading{
		{Window: "1h", UsedPct: 90, ResetsAt: reset}, {Window: "5h", UsedPct: 33, ResetsAt: reset}}})
	if err != nil {
		t.Fatalf("batch with one unknown window was refused: %v", err)
	}
	ws := r.windows(r.a)
	if len(ws) != 1 || ws["5h"].UsedPct != 33 {
		t.Fatalf("windows = %+v, want only 5h at 33", ws)
	}
	if r.logged(`"1h"`) != 1 || r.logged("p2-req") != 1 {
		t.Fatalf("logs = %q, want one line naming window 1h and source p2-req", r.logs)
	}
}

// test:quota-drop-logged-rate-limited (D-527 1): a dropped 5h reading (earlier
// reset time, or no reset time) is logged with the reason and source, once per
// window and reason per half hour, not on every 60s forward; an accepted
// reading logs nothing; a refused batch is logged with its source.
func TestQuotaDropLoggedRateLimited(t *testing.T) {
	t.Parallel()
	r := newQuotaRig(t)
	post := func(source string, w server.QuotaReading) {
		t.Helper()
		if err := client.Quota(r.ctx, r.sock, server.QuotaCommand{Harness: "claude", Source: source, Windows: []server.QuotaReading{w}}); err != nil {
			t.Fatal(err)
		}
	}
	now := r.clk.Now()
	post("p3-new", server.QuotaReading{Window: "5h", UsedPct: 10, ResetsAt: now.Add(5 * time.Hour).Unix()})
	if len(r.logs) != 0 {
		t.Fatalf("an accepted reading logged %q", r.logs)
	}
	for range 3 {
		post("p3-old", server.QuotaReading{Window: "5h", UsedPct: 90, ResetsAt: now.Add(time.Hour).Unix()})
		r.clk.Advance(time.Minute)
	}
	if r.logged("p3-old") != 1 || r.logged("5h") != 1 || r.logged("older") != 1 {
		t.Fatalf("logs = %q, want one line: window 5h, source p3-old, an older reset time", r.logs)
	}
	post("p3-none", server.QuotaReading{Window: "5h", UsedPct: 50})
	post("p3-none", server.QuotaReading{Window: "5h", UsedPct: 50})
	if r.logged("p3-none") != 1 || r.logged("resets_at") < 1 {
		t.Fatalf("logs = %q, want one missing-resets_at line", r.logs)
	}
	if w := r.windows(r.a)["5h"]; w.UsedPct != 10 || w.Source != "p3-new" {
		t.Fatalf("a dropped reading changed the window: %+v", w)
	}
	r.clk.Advance(31 * time.Minute)
	post("p3-old", server.QuotaReading{Window: "5h", UsedPct: 90, ResetsAt: now.Add(time.Hour).Unix()})
	if r.logged("p3-old") != 2 {
		t.Fatalf("logs = %q, want the drop logged again after the interval", r.logs)
	}
	if err := client.Quota(r.ctx, r.sock, server.QuotaCommand{Harness: "gemini", Source: "p3-bad"}); err == nil {
		t.Fatal("a harness other than claude was accepted")
	}
	if r.logged("p3-bad") != 1 {
		t.Fatalf("logs = %q, want the refused batch logged with its source", r.logs)
	}
}

// test:quota-reset-window-status (D-527 3): a window whose reset time has passed with no newer reading is
// reported as reset (waiting for a new reading); before that it is not; a new reading clears it.
func TestQuotaResetWindowStatus(t *testing.T) {
	t.Parallel()
	r := newQuotaRig(t)
	reset := r.clk.Now().Add(10 * time.Minute)
	if err := client.Quota(r.ctx, r.sock, server.QuotaCommand{Harness: "claude", Source: "p4",
		Windows: []server.QuotaReading{{Window: "5h", UsedPct: 77, ResetsAt: reset.Unix()}}}); err != nil {
		t.Fatal(err)
	}
	if w := r.windows(r.a)["5h"]; w.Reset {
		t.Fatalf("window before its reset reported as reset: %+v", w)
	}
	r.clk.Advance(11 * time.Minute)
	if w := r.windows(r.a)["5h"]; !w.Reset || w.UsedPct != 77 {
		t.Fatalf("window past its reset = %+v, want reset", w)
	}
	if err := client.Quota(r.ctx, r.sock, server.QuotaCommand{Harness: "claude", Source: "p4",
		Windows: []server.QuotaReading{{Window: "5h", UsedPct: 2, ResetsAt: r.clk.Now().Add(5 * time.Hour).Unix()}}}); err != nil {
		t.Fatal(err)
	}
	if w := r.windows(r.a)["5h"]; w.Reset || w.UsedPct != 2 {
		t.Fatalf("after a new reading = %+v, want live 2%%", w)
	}
}
