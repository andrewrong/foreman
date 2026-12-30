package tools

import (
	"strings"
	"testing"
	"time"
)

// PR-7 (D-340): --since reads the leading timestamp of every log shape the
// managed services really write, not only the Python-logging one. The fake
// clock says 12:00Z; --since 30m therefore cuts at 11:30Z. Zone-less stamps
// are read in the daemon's local zone, fixed here to UTC+8.
func TestProdLogSinceLogFormats(t *testing.T) {
	t.Parallel()
	zone := time.FixedZone("UTC+8", 8*3600)

	cases := []struct {
		name   string
		before string // 11:00Z, must be excluded
		after  string // 11:45Z, must be kept
		cont   string // a continuation line of the kept entry
	}{
		{"foremand-json",
			`{"time":"2026-12-08T19:00:00.164444+08:00","level":"INFO","msg":"old"}`,
			`{"time":"2026-12-08T11:45:00.164444Z","level":"INFO","msg":"new"}`, ""},
		{"json-ts-key",
			`{"level":"INFO","ts":"2026-12-08T11:00:00Z","msg":"old"}`,
			`{"level":"INFO","ts":"2026-12-08T19:45:00+08:00","msg":"new"}`, ""},
		{"slog-text",
			`time=2026-12-08T19:00:00.268+08:00 level=INFO msg="old" component=ot`,
			`time=2026-12-08T19:45:00.268+08:00 level=INFO msg="new" component=ot`, "  trailing continuation"},
		{"go-std-log",
			`2026/12/08 19:00:03 INFO old computefigures`,
			`2026/12/08 19:45:03 INFO new computefigures`, "  trailing continuation"},
		// Rust tracing with colour: every line opens with an SGR sequence
		// before the stamp, which is always UTC with microseconds and a Z.
		{"tracing-ansi",
			"\x1b[2m2026-12-08T11:00:00.123456Z\x1b[0m \x1b[32m INFO\x1b[0m \x1b[2mtypeless\x1b[0m\x1b[2m:\x1b[0m old",
			"\x1b[2m2026-12-08T11:45:00.123456Z\x1b[0m \x1b[32m INFO\x1b[0m \x1b[2mtypeless\x1b[0m\x1b[2m:\x1b[0m new", "  trailing continuation"},
		{"python-logging",
			`2026-12-08 19:00:21,763 INFO old rpc_done`,
			`2026-12-08 19:45:21,763 INFO new rpc_done`, "  trailing continuation"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.b.Zone = zone
			lines := []string{c.before, "  old continuation", c.after}
			if c.cont != "" {
				lines = append(lines, c.cont)
			}
			w.writeLog(lines...)
			got, err := w.do(Request{Project: "demo", Tool: "log", Target: "api", As: "ann", Since: "30m"})
			if err != nil {
				t.Fatal(err)
			}
			want := []string{c.after}
			if c.cont != "" {
				want = append(want, c.cont)
			}
			if g := strings.TrimSpace(got); g != strings.Join(want, "\n") {
				t.Errorf("--since 30m = %q, want %q", g, want)
			}
		})
	}
}

// PR-7: a log whose lines carry none of the recognised shapes still fails
// --since instead of silently ignoring it.
func TestProdLogSinceNoParseableTimestamp(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.writeLog(`{"msg":"no time key"}`, `{"time":"not a time"}`, `time=garbage level=INFO`, "05/12/2026 plain")
	_, err := w.do(Request{Project: "demo", Tool: "log", Target: "api", As: "ann", Since: "1h"})
	if err == nil || !strings.Contains(err.Error(), "--since needs timestamps but no line of the log starts with one") {
		t.Errorf("err = %v", err)
	}
}
