package tools

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// PR-7: only a declared [[service]] name is readable.
func TestProdLogServiceAllowlist(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.writeLog("2026-12-08T11:00:00Z hello")
	got, err := w.do(Request{Project: "demo", Tool: "log", Target: "api", As: "ann"})
	if err != nil || !strings.Contains(got, "hello") {
		t.Fatalf("declared service: %q, %v", got, err)
	}
	for _, name := range []string{"worker", "../api", w.log, "api/../api", ""} {
		_, err := w.do(Request{Project: "demo", Tool: "log", Target: name, As: "ann"})
		if !isDenied(err, "unknown-service") {
			t.Errorf("service %q: err = %v, want denied unknown-service", name, err)
		}
	}
	if e := w.last(); e.Result != "denied" || e.Tool != "log" {
		t.Errorf("audit = %+v", e)
	}
}

// PR-7: --since works on a leading timestamp (RFC3339 or YYYY-MM-DD HH:MM:SS),
// a line without one follows the line above it, --grep is a regex and --tail
// keeps the last N of what matches.
func TestProdLogSinceGrepTail(t *testing.T) {
	t.Parallel()
	zone := time.UTC // zone-less stamps are local time; pin it to the clock's zone
	w := newWorld(t)
	w.b.Zone = zone
	w.proj.Prod.LinesMax = 50
	w.writeLog(
		"2026-12-08T09:00:00Z old start",
		"  old continuation",
		"2026-12-08 10:30:00 mid error one",
		"  mid continuation of error",
		"2026-12-08T11:30:00+00:00 recent info",
		"2026-12-08T11:45:00.250Z recent error two",
		"    at stack frame",
		"2026-12-08 11:59:00 newest error three",
	)
	call := func(r Request) []string {
		t.Helper()
		r.Project, r.Tool, r.Target, r.As = "demo", "log", "api", "ann"
		got, err := w.do(r)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(got), "\n")
	}
	if got := call(Request{Since: "2h"}); len(got) != 6 || !strings.Contains(got[0], "mid error one") {
		t.Errorf("--since 2h = %q (the continuation of an older line must not leak in)", got)
	}
	if got := call(Request{Since: "30m"}); len(got) != 4 || !strings.Contains(got[0], "recent info") || !strings.Contains(got[2], "stack frame") {
		t.Errorf("--since 30m = %q", got)
	}
	if got := call(Request{Since: "2026-12-08T10:00:00Z"}); len(got) != 6 {
		t.Errorf("--since absolute = %q", got)
	}
	if got := call(Request{Grep: `error (two|three)`}); len(got) != 2 {
		t.Errorf("--grep = %q", got)
	}
	if got := call(Request{Tail: 2}); len(got) != 2 || !strings.Contains(got[1], "newest error three") {
		t.Errorf("--tail 2 = %q", got)
	}
	if got := call(Request{Since: "2h", Grep: "error", Tail: 1}); len(got) != 1 || !strings.Contains(got[0], "error three") {
		t.Errorf("since+grep+tail = %q", got)
	}
	if _, err := w.do(Request{Project: "demo", Tool: "log", Target: "api", As: "ann", Grep: "("}); err == nil {
		t.Error("an invalid regex was accepted")
	}
	// No parsable timestamp anywhere: --since is an error, not ignored.
	w.writeLog("plain line one", "plain line two")
	if _, err := w.do(Request{Project: "demo", Tool: "log", Target: "api", As: "ann", Since: "1h"}); err == nil || !strings.Contains(err.Error(), "timestamp") {
		t.Errorf("--since on a file with no timestamps: err = %v", err)
	}
	if got, err := w.do(Request{Project: "demo", Tool: "log", Target: "api", As: "ann"}); err != nil || !strings.Contains(got, "plain line two") {
		t.Errorf("no --since on the same file = %q, %v", got, err)
	}
}

// PR-7: at most prod.lines_max lines come back (the newest), marked truncated,
// and the audit row says so.
func TestProdLogLinesCap(t *testing.T) {
	t.Parallel()
	w := newWorld(t) // lines_max = 5
	var lines []string
	for i := 1; i <= 12; i++ {
		lines = append(lines, fmt.Sprintf("2026-12-08T11:%02d:00Z line %d", i, i))
	}
	w.writeLog(lines...)
	got, err := w.do(Request{Project: "demo", Tool: "log", Target: "api", As: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "line 7") || !strings.Contains(got, "line 8") || !strings.Contains(got, "line 12") {
		t.Errorf("kept the wrong lines:\n%s", got)
	}
	if !strings.Contains(got, "truncated") {
		t.Errorf("no truncated marker:\n%s", got)
	}
	if e := w.last(); !e.Truncated || e.Rows != 5 || e.Tool != "log" || e.Target != "api" {
		t.Errorf("audit = %+v", e)
	}
	w.writeLog(lines[:3]...)
	if got, _ = w.do(Request{Project: "demo", Tool: "log", Target: "api", As: "ann"}); strings.Contains(got, "truncated") {
		t.Errorf("small log marked truncated:\n%s", got)
	}
}
