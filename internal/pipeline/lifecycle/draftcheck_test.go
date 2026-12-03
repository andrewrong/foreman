package lifecycle

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// `foreman draft check` runs CheckDraft: whatever the inbox rejects it rejects
// with the same lines.
func TestDraftCheckMatchesInbox(t *testing.T) {
	e := newInboxEnv(t)
	bad := inboxDraft("R-p-1", "m")
	bad["spec"].(map[string]any)["goal"] = strings.Repeat("g", 501)
	bad["spec"].(map[string]any)["outcome"].([]any)[0].(map[string]any)["ears"] = "the system is nice"
	raw, err := json.Marshal(bad)
	if err != nil {
		t.Fatal(err)
	}
	checked := e.s.CheckDraft(context.Background(), raw)
	putInbox(t, e.home, "bad.json", raw)
	if _, err := e.s.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	errTxt, err := os.ReadFile(filepath.Join(InboxDir(e.home), "rejected", "bad.json.err.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if len(checked) < 2 || strings.Join(checked, "\n")+"\n" != string(errTxt) {
		t.Errorf("draft check %q differs from the inbox's reasons %q", checked, errTxt)
	}
	if !strings.Contains(string(errTxt), "E-SPEC.goal.max_len") || !strings.Contains(string(errTxt), "E-ACC.ears.rule") {
		t.Errorf("sample did not trigger the expected codes: %q", errTxt)
	}
}
