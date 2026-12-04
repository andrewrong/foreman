package sched

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:failed-start-keeps-output-tail (D-200): a session that failed to start
// twice (the launcher left no pid file) ends the Run as infra with the redacted
// tail of what the launcher printed.
func TestFailedStartKeepsOutputTail(t *testing.T) {
	dir := t.TempDir()
	body := "launcher: fork/exec: operation not permitted token ghp_" + "R7kQ2mX9vL4tP8wZ3bN6cD1fG5hJ0sA2yU9a"
	if err := os.WriteFile(filepath.Join(dir, "stderr.log"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	ev := startFailedEvent(dir)
	if ev.Name != model.EventInfra || !strings.Contains(ev.Detail, "(sandbox)") ||
		!strings.Contains(ev.Note, "operation not permitted") || strings.Contains(ev.Note, "ghp_") {
		t.Errorf("event = %+v", ev)
	}
}
