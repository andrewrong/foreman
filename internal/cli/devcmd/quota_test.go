package devcmd_test

import (
	"bytes"
	"context"
	"github.com/andrewrong/foreman/internal/cli/clitest"
	"github.com/andrewrong/foreman/internal/cli/devcmd"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/clock"
)

// statusStdin has the shape claude 2.1.352 sends: other top-level keys around rate_limits.
const statusStdin = `{"session_id":"s1","cwd":"/work/repo","model":{"id":"claude-opus-5-5"},"version":"2.1.352","context_window":{"used_percentage":12},"rate_limits":{"five_hour":{"used_percentage":27,"resets_at":1797601200},"seven_day":{"used_percentage":48,"resets_at":1797908400}}}`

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
	code := devcmd.QuotaAt(clk, []string{"statusline", "--window", "p0-req"}, &out, &errb)
	return code, out.String() + errb.String()
}

// test:quota-statusline-cli (D-521 1): `foreman quota statusline` run as the
// window's statusLine command prints the line, reaches the daemon over the
// socket once (the repeat within 60s is held back), and with the daemon down
// still prints and exits 0 without a word on stderr.
func TestQuotaStatuslineCli(t *testing.T) {
	home := clitest.ShortHome(t)
	t.Setenv("FOREMAN_HOME", home)
	t.Setenv("TMPDIR", t.TempDir())
	fake := clock.NewFake(time.Unix(1800000000, 0))
	var mu sync.Mutex
	var got []server.QuotaCommand
	clitest.ServeSource(t, home, server.Source{Quota: func(_ context.Context, c server.QuotaCommand) error {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, c)
		return nil
	}})
	for range 2 {
		if code, out := statuslineRun(t, fake, statusStdin); code != 0 || out != "5h 27% | 7d 48%\n" {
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
	if got[0].Harness != "claude" || got[0].Source != "p0-req" || len(got[0].Windows) != 2 || got[0].Windows[0].UsedPct != 27 || got[0].Windows[1].ResetsAt != 1797908400 {
		t.Fatalf("daemon got %+v", got)
	}
	t.Setenv("FOREMAN_HOME", clitest.ShortHome(t)) // no daemon there
	t.Setenv("TMPDIR", t.TempDir())
	if code, out := statuslineRun(t, fake, statusStdin); code != 0 || out != "5h 27% | 7d 48%\n" {
		t.Fatalf("daemon down: exit %d, out %q", code, out)
	}
}
