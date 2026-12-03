package lifecycle

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// oversizedDraft is a size m draft with 11 acceptance items, three layers and
// 950 estimated lines: three unmet split criteria at once (D-223 9).
func oversizedDraft(reqID string) map[string]any {
	d := inboxDraft(reqID, "m")
	d["est_lines"], d["layers"] = 950, []any{"data", "compute", "api"}
	var out []any
	for i := 1; i <= 11; i++ {
		out = append(out, map[string]any{"id": fmt.Sprintf("A%d", i), "ears": "当调用 Min(2, 3) 时，系统应当返回 2",
			"verify": "test", "verify_detail": "go test ./calc/... runs TestMin", "sandbox_ok": true})
	}
	d["spec"].(map[string]any)["outcome"] = out
	return d
}

func (e *inboxEnv) count(q string) int {
	e.t.Helper()
	var n int
	e.row(q, &n)
	return n
}

// An oversized draft in the inbox is rejected whole: the file moves to
// rejected/, its .err.txt and the one owner notice name every unmet criterion
// with the measured number, and nothing is stored: no requirement, no step, no
// planner Run (D-223 9, B02).
func TestDraftRejectionNoPlannerNoRequirement(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	ctx := context.Background()
	putInbox(t, e.home, "big.json", oversizedDraft("R-p-1"))
	if handled, err := e.s.Inbox(ctx); err != nil || !handled {
		t.Fatalf("inbox = %v, %v", handled, err)
	}
	for _, q := range []string{`SELECT COUNT(*) FROM requirements`, `SELECT COUNT(*) FROM steps`, `SELECT COUNT(*) FROM runs`} {
		if n := e.count(q); n != 0 {
			t.Errorf("%s = %d, a rejected draft stores nothing", q, n)
		}
	}
	if got := listDir(t, filepath.Join(InboxDir(e.home), "rejected")); !strings.Contains(got, "big.json") {
		t.Errorf("rejected/ holds %q", got)
	}
}

func TestBlueprintInvalidDraftRejectedInbox(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	ctx := context.Background()
	putInbox(t, e.home, "big.json", oversizedDraft("R-p-1"))
	if _, err := e.s.Inbox(ctx); err != nil {
		t.Fatal(err)
	}
	var msg string
	e.row(`SELECT message FROM notify_queue WHERE kind = 'intake_rejected'`, &msg)
	for _, want := range []string{"验收项 11 > 8", "估计行数 950 > 800", "层数 3 > 2"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the owner notice lacks %q:\n%s", want, msg)
		}
	}
	// The same file dropped again (the owner resubmits it unchanged) is told once per file name.
	if n := e.count(`SELECT COUNT(*) FROM notify_queue WHERE kind = 'intake_rejected'`); n != 1 {
		t.Errorf("%d notices, want 1", n)
	}
}

// 400 to 800 estimated lines is accepted and only recorded; 801 is refused.
func TestInboxLargeEstimate(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	ctx := context.Background()
	for i, lines := range []int{399, 400, 800, 801} {
		d := inboxDraft(fmt.Sprintf("R-p-%d", i+1), "m")
		d["est_lines"] = lines
		putInbox(t, e.home, fmt.Sprintf("d%d.json", lines), d)
	}
	if _, err := e.s.Inbox(ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT COUNT(*) FROM requirements`); n != 3 {
		t.Fatalf("%d requirements stored, want 399, 400 and 800", n)
	}
	for id, large := range map[string]int{"R-p-1": 0, "R-p-2": 1, "R-p-3": 1} {
		if got := e.count(fmt.Sprintf(`SELECT COALESCE(json_extract(spec, '$.sizing.large'), 0) FROM requirements WHERE id = '%s'`, id)); got != large {
			t.Errorf("%s: sizing.large = %d, want %d", id, got, large)
		}
	}
	if got := e.count(`SELECT json_extract(spec, '$.sizing.est_lines') FROM requirements WHERE id = 'R-p-3'`); got != 800 {
		t.Errorf("est_lines recorded as %d, want 800", got)
	}
}
