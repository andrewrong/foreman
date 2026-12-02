package sched

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// storedRun is the outcome and note the database holds for a Run.
func storedRun(t *testing.T, w *smWorld, runID string) (outcome, note string) {
	t.Helper()
	ctx := context.Background()
	err := w.stores.Work.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COALESCE(outcome, ''), COALESCE(note, '') FROM runs WHERE id = ?`, runID).Scan(&outcome, &note)
	})
	if err != nil {
		t.Fatal(err)
	}
	return outcome, note
}

// ownerAsks counts the asks and those that are H7 with the text in what.
func ownerAsks(t *testing.T, w *smWorld, text string) (asks, h7 int) {
	t.Helper()
	ctx := context.Background()
	err := w.stores.Work.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(h_item = 'H7' AND what LIKE ?), 0) FROM asks`, "%"+text+"%").Scan(&asks, &h7)
	})
	if err != nil {
		t.Fatal(err)
	}
	return asks, h7
}

// runEndNote is the note of the run-end log record of the Run.
func runEndNote(logs, runID string) string {
	for _, line := range strings.Split(strings.TrimSpace(logs), "\n") {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) == nil && rec["run"] == runID && rec["outcome"] == "infra" {
			n, _ := rec["note"].(string)
			return n
		}
	}
	return ""
}

// test:session-failure-reaches-run-note (D-200): the event a failed session's
// Collect returns reaches the stored run (runs.note, redacted tail included),
// the log line of the run end, and the next action the state machine gives it:
// infra stays with the step (a counted retry), needs_action asks the owner
// (H7) with the Chinese reason.
func TestSessionFailureReachesRunNote(t *testing.T) {
	cases := []struct {
		name     string
		ev       model.Event
		wantAsk  bool
		wantNote string
	}{
		{"sandbox failure is infra", model.Event{Name: model.EventInfra, Detail: "session exited with code 125 (sandbox)",
			Note: "session exited with code 125 | stderr tail: launcher: operation not permitted"}, false, "operation not permitted"},
		{"credential failure holds for the owner", model.Event{Name: model.EventNeedsAction, Detail: "模型会话认证失败（凭据过期或未登录）",
			Note: "session exited with code 1 | stderr tail: Please run /login"}, true, "run /login"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newTestWorld(t)
			var buf bytes.Buffer
			w.s.d.Log = slog.New(slog.NewJSONHandler(&buf, nil))
			if _, err := w.submit(); err != nil {
				t.Fatal(err)
			}
			w.until(t, "the coder session runs", func(smSnap) bool { return len(w.liveDirs()) == 1 })
			dir := w.liveDirs()[0]
			runID := filepath.Base(dir)
			w.finish[runID] = c.ev
			w.procs[dir].alive = false
			for range 4 {
				if _, err := w.s.Tick(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			if outcome, note := storedRun(t, w, runID); outcome != "infra" || !strings.Contains(note, c.wantNote) {
				t.Errorf("run %s: outcome %q note %q, want infra containing %q", runID, outcome, note, c.wantNote)
			}
			if asks, h7 := ownerAsks(t, w, "认证失败"); (asks > 0) != c.wantAsk || (c.wantAsk && h7 != 1) {
				t.Errorf("asks %d (H7 with the Chinese reason: %d), want ask=%v", asks, h7, c.wantAsk)
			}
			if n := runEndNote(buf.String(), runID); !strings.Contains(n, c.wantNote) {
				t.Errorf("the run-end log line has no note with %q:\n%s", c.wantNote, buf.String())
			}
		})
	}
}

// test:failed-start-keeps-output-tail (D-200): a session that failed to start
// twice (the launcher left no pid file) ends the Run as infra with the redacted
// tail of what the launcher printed.
func TestFailedStartKeepsOutputTail(t *testing.T) {
	dir := t.TempDir()
	body := "launcher: fork/exec: operation not permitted token ghp_" + strings.Repeat("b", 36)
	if err := os.WriteFile(filepath.Join(dir, "stderr.log"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	ev := startFailedEvent(dir)
	if ev.Name != model.EventInfra || !strings.Contains(ev.Detail, "(sandbox)") ||
		!strings.Contains(ev.Note, "operation not permitted") || strings.Contains(ev.Note, "ghp_") {
		t.Errorf("event = %+v", ev)
	}
}
