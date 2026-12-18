package logging

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// D-108: records land in logs/foremand.jsonl as JSON stamped by the injected
// clock, and stdout gets the readable line of the same record.
func TestLoggerWritesJSONFileAndTextLine(t *testing.T) {
	home := t.TempDir()
	at := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	var out bytes.Buffer
	log, closer, err := NewLogger(home, &out, clock.NewFake(at))
	if err != nil {
		t.Fatal(err)
	}
	log.Info("s1 run_ok -> running/check", "project", "p", "req", "R1", "step", "R1/S1", "run", "u1", "detail", "")
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(LogFile(home))
	if err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(raw), &rec); err != nil {
		t.Fatalf("log file line is not JSON: %q", raw)
	}
	if rec["req"] != "R1" || rec["step"] != "R1/S1" || rec["run"] != "u1" || rec["project"] != "p" {
		t.Errorf("record lacks identity attributes: %v", rec)
	}
	if ts, _ := rec["time"].(string); !strings.HasPrefix(ts, "2026-11-29T08:00:00") {
		t.Errorf("record time %v does not come from the injected clock", rec["time"])
	}
	line := out.String()
	if !strings.HasPrefix(line, "s1 run_ok -> running/check") || !strings.Contains(line, "req=R1") || strings.Contains(line, "detail=") {
		t.Errorf("stdout line = %q", line)
	}
}

// D-509: a failing tick is logged at the error level, not as routine info.
func TestTickErrorLoggedAtError(t *testing.T) {
	var buf bytes.Buffer
	Say(slog.New(slog.NewJSONHandler(&buf, nil)), io.Discard, slog.LevelError, "tick: error: B06: boom", "error", "B06: boom")
	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatal(err)
	}
	if rec["level"] != "ERROR" || rec["error"] != "B06: boom" {
		t.Errorf("record = %v", rec)
	}
	var line bytes.Buffer
	Say(nil, &line, slog.LevelError, "plain")
	if line.String() != "plain\n" {
		t.Errorf("without a logger: %q", line.String())
	}
}
