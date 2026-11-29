package failure

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// Identical consecutive entries are written once; a different one after them
// is written, and the same one again after that is not "consecutive".
func TestIssueLogDedupesConsecutiveEntries(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	l := NewIssueLog(home, clock.NewFake(time.Unix(1_800_000_000, 0)))
	e := IssueEntry{Project: "a", Where: "R-a-1/S1", Class: "env", Command: "go test ./...", Head: "h1", Reason: "operation not permitted"}
	for _, x := range []IssueEntry{e, e, {Project: "a", Where: "health", Class: "env", Command: "go test ./...", Head: "h1", Reason: "operation not permitted"}, e} {
		if err := l.Add(x); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(l.Entries()); got != 3 {
		t.Errorf("%d entries, want 3 (the immediate repeat dropped)", got)
	}
	// A new process reads the last line before deciding.
	l2 := NewIssueLog(home, clock.NewFake(time.Unix(1_800_000_000, 0)))
	if err := l2.Add(e); err != nil {
		t.Fatal(err)
	}
	if got := len(l2.Entries()); got != 3 {
		t.Errorf("%d entries after a restart, want 3", got)
	}
}
