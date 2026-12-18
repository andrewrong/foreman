package window

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/claude"
)

// test:window-statusline-setting (D-521 1): every window, main and
// requirement alike, gets the quota statusLine through its own --settings.
func TestWindowStatuslineSetting(t *testing.T) {
	r := newRig(t)
	for _, id := range []string{"main", "p0-req"} {
		r.ok("add", id)
		r.ok("_exec", id)
		st := r.settings().Status
		want := "FOREMAN_HOME='" + r.home + "' '" + r.exe + "' quota statusline --window " + id
		if st.Type != "command" || st.Command != want {
			t.Fatalf("%s statusLine: %+v, want command %q", id, st, want)
		}
	}
}

const statusJSON = `{"rate_limits":{"five_hour":{"used_percentage":23.4,"resets_at":1800003000},"seven_day":{"used_percentage":41,"resets_at":1800500000}}}`

type statusRig struct {
	s     StatusLine
	clk   *clock.Fake
	sent  [][]claude.StatusWindow
	fails bool
}

func newStatusRig(t *testing.T) *statusRig {
	r := &statusRig{clk: clock.NewFake(time.Unix(1_800_000_000, 0))}
	r.s = StatusLine{Clock: r.clk, Window: "p0-req", TmpDir: t.TempDir(), Forward: func(_ context.Context, ws []claude.StatusWindow) error {
		if r.fails {
			return errors.New("daemon down")
		}
		r.sent = append(r.sent, ws)
		return nil
	}}
	return r
}

func (r *statusRig) run(in string) string {
	var out bytes.Buffer
	r.s.Run(strings.NewReader(in), &out)
	return out.String()
}

// test:window-statusline-throttle (D-521 2): a reading is forwarded when its
// values changed or 60s passed since the last forward, and not otherwise; a
// missing rate_limits forwards nothing; the line is printed either way.
func TestWindowStatuslineThrottle(t *testing.T) {
	r := newStatusRig(t)
	if got := r.run(statusJSON); got != "5h 23% | 7d 41%\n" || len(r.sent) != 1 {
		t.Fatalf("first render: %q sent %d", got, len(r.sent))
	}
	r.clk.Advance(30 * time.Second)
	r.run(statusJSON)
	if len(r.sent) != 1 {
		t.Fatalf("unchanged reading within 60s forwarded again: %d", len(r.sent))
	}
	r.run(strings.Replace(statusJSON, "23.4", "24.1", 1))
	if len(r.sent) != 2 || r.sent[1][0].UsedPct != 24.1 {
		t.Fatalf("changed reading not forwarded: %+v", r.sent)
	}
	r.clk.Advance(61 * time.Second)
	r.run(strings.Replace(statusJSON, "23.4", "24.1", 1))
	if len(r.sent) != 3 {
		t.Fatalf("reading older than 60s not forwarded: %d", len(r.sent))
	}
	if got := r.run(`{"model":{"display_name":"Opus"}}`); strings.TrimSpace(got) != "" || len(r.sent) != 3 {
		t.Fatalf("no rate_limits: printed %q, sent %d", got, len(r.sent))
	}
}

// test:window-statusline-daemon-down (D-521 2): a daemon that is down or an
// unwritable temp dir never stops the line from printing; the next render
// tries again because nothing was recorded as forwarded.
func TestWindowStatuslineDaemonDown(t *testing.T) {
	r := newStatusRig(t)
	r.fails = true
	if got := r.run(statusJSON); got != "5h 23% | 7d 41%\n" {
		t.Fatalf("line: %q", got)
	}
	r.fails = false
	r.run(statusJSON)
	if len(r.sent) != 1 {
		t.Fatalf("retry after failure: %d forwards", len(r.sent))
	}
	r.s.TmpDir = filepath.Join(os.TempDir(), "foreman-no-such-dir-521")
	r.clk.Advance(2 * time.Minute)
	if got := r.run(statusJSON); got != "5h 23% | 7d 41%\n" {
		t.Fatalf("line with unwritable state dir: %q", got)
	}
}
