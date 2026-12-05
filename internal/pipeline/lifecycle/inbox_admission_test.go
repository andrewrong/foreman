package lifecycle

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// After the rectification deadline an unadmitted project refuses new intake
// (D-323): the draft is rejected with the reason and nothing is stored; once the
// project is accepting again the same draft is submitted.
func TestInboxRefusesIntakeAfterAdmissionDeadline(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	ctx := context.Background()
	e.s.d.Accepting = func(string) (bool, string) { return false, "admission deadline 2026-12-01 passed: S1 offline build" }
	putInbox(t, e.home, "min.json", inboxDraft("R-p-1", "s"))
	if _, err := e.s.Inbox(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	e.row(`SELECT COUNT(*) FROM requirements`, &n)
	if n != 0 {
		t.Fatalf("%d requirements stored for a closed project", n)
	}
	raw, err := os.ReadFile(filepath.Join(InboxDir(e.home), "rejected", "min.json.err.txt"))
	if err != nil || !strings.Contains(string(raw), "intake closed") || !strings.Contains(string(raw), "S1") {
		t.Fatalf("rejection reason = %q, %v", raw, err)
	}

	e.s.d.Accepting = func(string) (bool, string) { return true, "" }
	putInbox(t, e.home, "min2.json", inboxDraft("R-p-1", "s"))
	if _, err := e.s.Inbox(ctx); err != nil {
		t.Fatal(err)
	}
	e.row(`SELECT COUNT(*) FROM requirements WHERE id = 'R-p-1'`, &n)
	if n != 1 {
		t.Fatalf("accepting project stored %d requirements, want 1", n)
	}
}
