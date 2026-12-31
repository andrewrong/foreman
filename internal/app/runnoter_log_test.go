package app

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"
)

// D-257: the noter's cost line is a normal event, not a warning.
func TestNoterCostLoggedAtInfo(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	n := &harnessNoter{log: slog.New(slog.NewJSONHandler(&buf, nil)),
		logf: func(string, ...any) { t.Error("cost line went to the WARN logf") }}
	n.noteCost("daily", 3, 0.5)
	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatal(err)
	}
	if rec["level"] != "INFO" || rec["msg"] != "run notes: daily over 3 records cost $0.5000" {
		t.Errorf("record = %v", rec)
	}
}
