package lifecycle

import (
	"context"
	"strings"
	"testing"
)

func lastLine(s string) string { return s[strings.LastIndex(s, "\n")+1:] }

// TestOwnerOutcomeRejectedNotice: a rejected inbox draft queues one line naming
// the requirement (or the file) and the first reason, once per file (D-360).
func TestOwnerOutcomeRejectedNotice(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	ctx := context.Background()
	draft := oversizedDraft("R-p-1")
	draft["spec"].(map[string]any)["title"], draft["spec"].(map[string]any)["goal"] = "Draft title", "Draft goal"
	putInbox(t, e.home, "big.json", draft)
	if _, err := e.s.Inbox(ctx); err != nil {
		t.Fatal(err)
	}
	// A crash between the queue write and the move retries under the same name.
	if err := e.s.queueRejectOutcome(ctx, "big.json", []byte(`{"req_id":"R-p-1"}`), "again"); err != nil {
		t.Fatal(err)
	}
	var msg string
	e.row(`SELECT message FROM notify_queue WHERE kind = 'outcome_rejected'`, &msg)
	if !strings.HasPrefix(msg, "R-p-1 「Draft title」 intake 已拒绝：") || !strings.Contains(msg, "〔目标：Draft goal〕") || strings.Count(msg, "\n") != 1 {
		t.Errorf("outcome line %q", msg)
	}
	if n := e.count(`SELECT COUNT(*) FROM notify_queue WHERE kind = 'outcome_rejected'`); n != 1 {
		t.Errorf("%d outcome_rejected rows, want 1", n)
	}
}

// TestOwnerOutcomeRejectedSaysNoAction: the closing line of a rejected draft says
// the owner has nothing to do (task 404).
func TestOwnerOutcomeRejectedSaysNoAction(t *testing.T) {
	t.Parallel()
	ie := newInboxEnv(t)
	putInbox(t, ie.home, "big.json", oversizedDraft("R-p-1"))
	if _, err := ie.s.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	var msg string
	ie.row(`SELECT message FROM notify_queue WHERE kind = 'outcome_rejected'`, &msg)
	if !strings.HasPrefix(lastLine(msg), "你要做的：无需操作（") {
		t.Errorf("rejected notice: %q", msg)
	}
}
