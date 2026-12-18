package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/clock"
)

const statusStdin = `{"rate_limits":{"five_hour":{"used_percentage":23.4,"resets_at":1800003000},"seven_day":{"used_percentage":41,"resets_at":1800500000}}}`

func statuslineRun(t *testing.T, clk clock.Clock, stdin string) (int, string) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(stdin)
	_, _ = f.Seek(0, 0)
	old := os.Stdin
	os.Stdin = f
	t.Cleanup(func() { os.Stdin = old; f.Close() })
	var out, errb bytes.Buffer
	code := runQuotaAt(clk, []string{"statusline", "--window", "p0-req"}, &out, &errb)
	return code, out.String() + errb.String()
}

// test:quota-statusline-cli (D-521 1): `foreman quota statusline` run as the
// window's statusLine command prints the line, reaches the daemon over the
// socket once (the repeat within 60s is held back), and with the daemon down
// still prints and exits 0 without a word on stderr.
func TestQuotaStatuslineCli(t *testing.T) {
	home := shortHome(t)
	t.Setenv("FOREMAN_HOME", home)
	t.Setenv("TMPDIR", t.TempDir())
	fake := clock.NewFake(time.Unix(1800000000, 0))
	var mu sync.Mutex
	var got []server.QuotaCommand
	serveSource(t, home, server.Source{Quota: func(_ context.Context, c server.QuotaCommand) error {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, c)
		return nil
	}})
	for range 2 {
		if code, out := statuslineRun(t, fake, statusStdin); code != 0 || out != "5h 23% | 7d 41%\n" {
			t.Fatalf("exit %d, out %q", code, out)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("repeat within 60s was forwarded: %d calls", len(got))
	}
	mu.Unlock()
	fake.Advance(61 * time.Second)
	statuslineRun(t, fake, statusStdin)
	mu.Lock()
	if len(got) != 2 {
		t.Fatalf("no forward after 61s: %d calls", len(got))
	}
	if len(got) != 2 || got[0].Harness != "claude" || len(got[0].Windows) != 2 || got[0].Windows[0].UsedPct != 23.4 || got[0].Windows[1].ResetsAt != 1800500000 {
		t.Fatalf("daemon got %+v", got)
	}
	t.Setenv("FOREMAN_HOME", shortHome(t)) // no daemon there
	t.Setenv("TMPDIR", t.TempDir())
	if code, out := statuslineRun(t, fake, statusStdin); code != 0 || strings.Contains(out, "daemon") || out != "5h 23% | 7d 41%\n" {
		t.Fatalf("daemon down: exit %d, out %q", code, out)
	}
}
