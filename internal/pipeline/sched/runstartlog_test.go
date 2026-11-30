package sched

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

// test:run-start-logged-after-launch (D-149): a session Run held back while
// pending (drain, breaker) logs no "run start"; the line comes once its launch
// is confirmed, and only once.
func TestRunStartLoggedAfterLaunch(t *testing.T) {
	ctx := context.Background()
	s, _, halted, _ := drainEnv(t)
	var buf bytes.Buffer
	s.d.Log = slog.New(slog.NewJSONHandler(&buf, nil))
	*halted = true
	for i := 0; i < 2; i++ {
		if _, err := s.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(buf.String(), "run start") {
		t.Fatalf("a Run that never launched logged its start:\n%s", buf.String())
	}
	*halted = false
	for i := 0; i < 3; i++ {
		if _, err := s.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(buf.String(), "run start"); n != 1 {
		t.Fatalf("%d run start lines after the launch, want 1:\n%s", n, buf.String())
	}
}
