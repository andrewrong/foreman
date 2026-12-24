package logging

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestFileLimitTarget(t *testing.T) {
	const inf = ^uint64(0) >> 1
	for _, c := range []struct {
		name                string
		cur, hard, kern, to uint64
	}{
		{"soft 256 raised to the cap", 256, inf, 0, 65536},
		{"hard below the cap", 256, 10240, 0, 10240},
		{"darwin kernel limit below the cap", 256, inf, 24576, 24576},
		{"kernel limit above the cap", 256, inf, 1 << 20, 65536},
		{"already high is never lowered", 100000, inf, 0, 100000},
		{"hard equal to soft", 256, 256, 0, 256},
	} {
		if got := fileLimitTarget(c.cur, c.hard, c.kern); got != c.to {
			t.Errorf("%s: fileLimitTarget(%d, %d, %d) = %d, want %d", c.name, c.cur, c.hard, c.kern, got, c.to)
		}
	}
}

// TestRaiseFileLimitRaisesSoftLimit: the real syscall; the limit a child would
// inherit is not lower than before, and one line is logged.
func TestRaiseFileLimitRaisesSoftLimit(t *testing.T) {
	var buf bytes.Buffer
	before, after := RaiseFileLimit(slog.New(slog.NewTextHandler(&buf, nil)))
	if after < before || after == 0 {
		t.Fatalf("limit %d -> %d", before, after)
	}
	if n := strings.Count(buf.String(), "\n"); n != 1 || !strings.Contains(buf.String(), "before=") {
		t.Fatalf("want one before/after line, got %q", buf.String())
	}
}
