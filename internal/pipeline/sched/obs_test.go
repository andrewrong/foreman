package sched

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// D-108, D-257: a run end is one JSON record with the run's attributes; the
// reviewer asking for changes is normal flow (INFO), a failure is a warning.
func TestRunEndLogLevels(t *testing.T) {
	var buf bytes.Buffer
	s := &Scheduler{d: Deps{Log: slog.New(slog.NewJSONHandler(&buf, nil))}}
	s.obs = map[string]runAttrs{"u1": {project: "p", req: "R-p-1", step: "R-p-1/S1", run: "u1"}}
	s.logRunEnd("u1", model.Event{Name: model.EventReviewChanges, Detail: "boom"})
	s.logRunEnd("u2", model.Event{Name: model.EventInfra, Detail: "net"})
	var recs []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatal(err)
		}
		recs = append(recs, m)
	}
	if len(recs) != 2 {
		t.Fatalf("%d records, want 2: %s", len(recs), buf.String())
	}
	if r := recs[0]; r["outcome"] != "review_changes" || r["level"] != "INFO" || r["detail"] != "boom" || r["run"] != "u1" || r["req"] != "R-p-1" || r["project"] != "p" {
		t.Errorf("review_changes record = %v", r)
	}
	if r := recs[1]; r["outcome"] != "infra" || r["level"] != "WARN" {
		t.Errorf("infra record = %v", r)
	}
}
