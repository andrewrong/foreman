package sched

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// D-108: a transition is one JSON record carrying project, req, step and run.
func TestTransitionLogsRunAttributes(t *testing.T) {
	ctx := context.Background()
	s, home := multiEnv(t, newTestProject().project("p"))
	var buf bytes.Buffer
	s.d.Log = slog.New(slog.NewJSONHandler(&buf, nil))
	putInbox(t, home, "a.json", inboxDraft("R-p-1", "s"))
	if _, err := s.Drafts().Inbox(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	// Tick already started the step's real Run (r1). A step has one live Run at
	// a time, so retire it from the attribute map before injecting u1; with both
	// present, logTransition picks between them by map order.
	s.obsMu.Lock()
	clear(s.obs)
	s.obsMu.Unlock()
	s.logRunStart(runRow{ID: "u1", Role: "coder", Model: "m"}, "R-p-1", "R-p-1/S1")
	if _, err := s.apply(ctx, "R-p-1/S1", state.Event{Name: model.EventRunOK, Detail: "why"}); err != nil {
		t.Fatal(err)
	}
	s.logRunEnd("u1", model.Event{Name: model.EventInfra, Detail: "boom"})

	var transition, runEnd map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("not a JSON line: %q", line)
		}
		switch {
		case rec["event"] == model.EventRunOK:
			transition = rec
		case rec["outcome"] != nil:
			runEnd = rec
		}
	}
	for k, want := range map[string]string{"project": "p", "req": "R-p-1", "step": "R-p-1/S1", "run": "u1"} {
		if transition[k] != want {
			t.Errorf("transition record %s = %v, want %s (record %v)", k, transition[k], want, transition)
		}
	}
	if runEnd["outcome"] != "infra" || runEnd["detail"] != "boom" || runEnd["run"] != "u1" || runEnd["req"] != "R-p-1" {
		t.Errorf("run end record = %v", runEnd)
	}
	s.logRunEnd("u2", model.Event{Name: model.EventReviewChanges}) // D-257: normal reviewer outcome, INFO
	if !strings.Contains(buf.String(), `"level":"INFO","msg":"run end: u2 review_changes"`) {
		t.Errorf("review_changes run end: %s", buf.String())
	}
}
