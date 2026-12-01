package sched

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

// test:wait-cause-logged-on-change (D-186): a Run held back by a drain is
// logged once with its cause however many Ticks it stays held, and once more
// when the launch ends the wait.
func TestWaitCauseLoggedOnChange(t *testing.T) {
	ctx := context.Background()
	s, _, halted, _ := drainEnv(t)
	var buf bytes.Buffer
	s.d.Log = slog.New(slog.NewJSONHandler(&buf, nil))
	*halted = true
	for i := 0; i < 3; i++ {
		if _, err := s.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(buf.String(), `"event":"wait_cause"`); n != 1 {
		t.Fatalf("%d wait_cause lines while held, want 1:\n%s", n, buf.String())
	}
	*halted = false
	for i := 0; i < 3; i++ {
		if _, err := s.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(buf.String(), `"event":"wait_cause"`); n != 2 {
		t.Fatalf("%d wait_cause lines after the launch, want 2:\n%s", n, buf.String())
	}
}
