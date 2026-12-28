package quota

import (
	"context"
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
	"github.com/andrewrong/foreman/internal/harness/agy"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/testkit"
)

func composeQuota(t *testing.T, f *Fixture, clk clock.Clock) *app.App {
	t.Helper()
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	a, err := app.Compose(context.Background(), f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

// test:quota-statusline-end-to-end (D-521 1, 2, 4): readings that several
// windows post over the real socket, in no particular order and at the same
// time, converge in the daemon to one row per window with the daemon's receive
// time; the status marks them stale after 30 minutes; the rows survive a
// restart; a harness the endpoint does not accept is refused.
func TestQuotaStatuslineEndToEnd(t *testing.T) {
	t.Parallel()
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	a := composeQuota(t, f, clk)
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
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(ctx, ln, server.Source{Quota: a.QuotaHook(clk, nil)}.Handler())
	}()
	t.Cleanup(func() { cancel(); <-done })
	sock := server.SocketPath(home)

	r0, r1 := clk.Now().Add(time.Hour).Unix(), clk.Now().Add(6*time.Hour).Unix()
	r7 := clk.Now().Add(100 * time.Hour).Unix()
	reports := []server.QuotaCommand{
		{Harness: "claude", Windows: []server.QuotaReading{{Window: "5h", UsedPct: 10, ResetsAt: r1}, {Window: "7d", UsedPct: 20, ResetsAt: r7}}},
		{Harness: "claude", Windows: []server.QuotaReading{{Window: "5h", UsedPct: 30, ResetsAt: r1}}},
		{Harness: "claude", Windows: []server.QuotaReading{{Window: "5h", UsedPct: 95, ResetsAt: r0}, {Window: "7d", UsedPct: 40, ResetsAt: r7}}}, // the 5h window before the current one
		{Harness: "claude", Windows: []server.QuotaReading{{Window: "5h", UsedPct: 5, ResetsAt: r1}, {Window: "7d", UsedPct: 35, ResetsAt: r7}}},
	}
	var wg sync.WaitGroup
	for _, c := range reports {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := client.Quota(ctx, sock, c); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if err := client.Quota(ctx, sock, server.QuotaCommand{Harness: "gemini", Windows: reports[0].Windows}); err == nil {
		t.Error("a harness other than claude was accepted")
	}

	check := func(a *app.App, stale bool) {
		t.Helper()
		q := a.ResourceStatus(context.Background()).Quota
		if q == nil || len(q.Windows) != 2 {
			t.Fatalf("quota = %+v, want two windows", q)
		}
		w5, w7 := q.Windows[0], q.Windows[1]
		if w5.Window != "5h" || w5.Harness != "claude" || w5.UsedPct != 30 || w5.ResetsAt.Unix() != r1 || w5.Stale != stale {
			t.Errorf("5h = %+v (stale want %v)", w5, stale)
		}
		if w7.Window != "7d" || w7.UsedPct != 40 || w7.ResetsAt.Unix() != r7 || w7.Stale != stale {
			t.Errorf("7d = %+v (stale want %v)", w7, stale)
		}
		if !w5.MeasuredAt.Equal(time.Unix(1_800_000_000, 0)) {
			t.Errorf("measured_at = %v, want the daemon's receive time", w5.MeasuredAt)
		}
	}
	check(a, false)
	clk.Advance(29 * time.Minute)
	check(a, false)
	clk.Advance(2 * time.Minute)
	check(a, true)
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	check(composeQuota(t, f, clk), true)
}

// test:quota-agy-poll (D-521 3): the daemon polls agy for its model group
// quota when the reading is missing or older than 15 minutes, shows it in the
// status next to the claude windows, and polls again only when it is old. An
// agy that is not installed records nothing and is logged once.
func TestQuotaAgyPoll(t *testing.T) {
	t.Parallel()
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	a := composeQuota(t, f, clk)
	calls := filepath.Join(t.TempDir(), "calls")
	fake := filepath.Join(t.TempDir(), "agy")
	capture, err := filepath.Abs(filepath.Join("..", "..", "..", "harness", "agy", "testdata", "usage.json")) // the real agy 1.5.32 capture
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho x >> " + calls + "\ncat " + capture + "\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	p := a.UseAgyUsage(agy.Consult{Command: fake}, clk, func(string, ...any) {})
	ctx := context.Background()
	<-p.Request(ctx)
	q := a.ResourceStatus(ctx).Quota
	if q == nil {
		t.Fatal("no quota after poll")
	}
	// Three enabled buckets; the disabled gemini 5h bucket is absent, not 0% used.
	// Both groups stay apart through the account, each with its own 5h and 7d.
	got := map[string]int64{}
	for _, w := range q.Windows {
		if w.Harness != "agy" {
			t.Fatalf("window %+v is not agy", w)
		}
		got[w.Account+"/"+w.Window] = w.UsedPct
	}
	want := map[string]int64{"gemini-models/7d": 100, "claude-and-gpt-models/7d": 79, "claude-and-gpt-models/5h": 0}
	if len(got) != len(want) {
		t.Fatalf("quota after poll = %+v", q.Windows)
	}
	for k, v := range want {
		if g, ok := got[k]; !ok || g != v {
			t.Fatalf("%s = %d (present %v), want %d: %+v", k, g, ok, v, q.Windows)
		}
	}
	<-p.Request(ctx)
	clk.Advance(10 * time.Minute)
	<-p.Request(ctx)
	if b, _ := os.ReadFile(calls); strings.Count(string(b), "x") != 1 {
		t.Fatalf("a fresh reading was polled again: %q", b)
	}
	clk.Advance(6 * time.Minute)
	<-p.Request(ctx)
	if b, _ := os.ReadFile(calls); strings.Count(string(b), "x") != 2 {
		t.Fatalf("a 16 minute old reading was not polled: %q", b)
	}

	b := composeQuota(t, NewFixture(t), clk)
	var logs []string
	missing := b.UseAgyUsage(agy.Consult{Command: filepath.Join(t.TempDir(), "absent")}, clk, func(f string, args ...any) { logs = append(logs, f) })
	for range 3 {
		<-missing.Request(ctx)
		clk.Advance(20 * time.Minute)
	}
	if q := b.ResourceStatus(ctx).Quota; q != nil && len(q.Windows) != 0 {
		t.Fatalf("missing agy recorded %+v", q.Windows)
	}
	if len(logs) != 1 {
		t.Fatalf("missing agy logged %d times, want once: %v", len(logs), logs)
	}
}
