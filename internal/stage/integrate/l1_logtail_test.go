package integrate

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/forge/ops"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

// TestL1FailureCarriesRedactedLogTail (PF-CTX, ACR-01): the finding of a
// failed L1 carries the informative job-log lines, cleaned and redacted, within
// 80 lines and 8000 chars; an unreadable log leaves names only.
func TestL1FailureCarriesRedactedLogTail(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const stamp = "2026-05-01T10:00:00.1234567Z "
	var b strings.Builder
	for i := 0; i < 300; i++ {
		b.WriteString(stamp + "\x1b[36mnoise line " + strings.Repeat("x", 60) + "\x1b[0m\n")
	}
	b.WriteString(stamp + "\x1b[31m FAIL \x1b[39m src/cart.test.ts > cart > adds items\n")
	b.WriteString(stamp + "AssertionError: expected 2 to be 3 for zed" + "@corp." + "io\n")
	b.WriteString(stamp + " Test Files  1 failed (1)\n")
	for i := 0; i < 300; i++ {
		b.WriteString(stamp + "teardown noise " + strings.Repeat("y", 60) + "\n")
	}
	w := newWorld(t)
	w.gh.runs = []ops.Run{{ID: 41, Status: "completed", Conclusion: "failure", HeadSHA: "h"}}
	w.gh.logs = map[int64]string{1: b.String()} // job 2 has no log: the fetch fails
	checks := []ops.CheckRun{failedJob(1, "web", "failure"), failedJob(2, "pyside", "failure")}
	res, err := ctxmd.ReadL1(ctx, ctxmd.L1Env{Ops: w.env.Ops, Repo: w.env.Repo}, w.l1(checks, 0, new([]string)))
	if err != nil || res.State != ctxmd.L1Fail || res.Event == nil {
		t.Fatalf("state %v err %v event %+v, want l1_fail", res.State, err, res.Event)
	}
	tail := res.Event.LogTail
	for _, want := range []string{"== web", "FAIL  src/cart.test.ts > cart > adds items", "AssertionError: expected 2 to be 3", "[redacted:email]", "Test Files  1 failed"} {
		if !strings.Contains(tail, want) {
			t.Errorf("log tail lacks %q:\n%s", want, tail)
		}
	}
	for _, bad := range []string{"2026-05-01T", "\x1b", "corp." + "io"} {
		if strings.Contains(tail, bad) {
			t.Errorf("log tail must not contain %q:\n%s", bad, tail)
		}
	}
	if n := strings.Count(tail, "\n") + 1; n > 80 || len(tail) > 8000 {
		t.Errorf("log tail has %d lines, %d chars; want <= 80 and <= 8000", n, len(tail))
	}

	// Every log unreadable: the names alone are carried on, and L1 still reads.
	w.gh.logs = nil
	res, err = ctxmd.ReadL1(ctx, ctxmd.L1Env{Ops: w.env.Ops, Repo: w.env.Repo}, w.l1(checks, 0, new([]string)))
	if err != nil || res.Event == nil || res.Event.LogTail != "L1 check runs failed: web, pyside" {
		t.Errorf("err %v event %+v, want a names-only log tail", err, res.Event)
	}
}
