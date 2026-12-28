package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/bpapply"
)

// recCleaner records the calls of the cleanup and fails the first failN calls
// of PRClose.
type recCleaner struct {
	calls []string
	failN int
}

func (c *recCleaner) RemoveSessionRepo(dir string) error {
	c.calls = append(c.calls, "repo:"+dir)
	return nil
}

func (c *recCleaner) PRClose(_ context.Context, reqID string, n int) error {
	c.calls = append(c.calls, fmt.Sprintf("close:%s#%d", reqID, n))
	if c.failN > 0 {
		c.failN--
		return errors.New("forge unavailable")
	}
	return nil
}

func (*recCleaner) SweepRefs(context.Context, string, bool, int) error { return nil }

func (c *recCleaner) RefDelete(_ context.Context, reqID, branch string) error {
	c.calls = append(c.calls, "branch:"+reqID+":"+branch)
	return nil
}

// A dropped requirement with an open pull request, a remote branch and a
// session repo gets all three cleaned, once; a second pass does nothing; a
// forge failure is retried on the next pass without blocking the repo removal;
// a requirement that is not dropped is untouched; the session repo stays while
// a Run lives (state-machine.yaml reconciler, "dropped 且有会话仓库 / 打开的 PR /
// 远端分支").
func TestReconcileDroppedCleanup(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	ctx := context.Background()
	db := e.s.d.DB
	exec := func(q string, args ...any) {
		t.Helper()
		if err := db.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err }); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"R-p-1", "R-p-2", "R-p-3", "R-p-4"} {
		putInbox(t, e.home, id+".json", inboxDraft(id, "s"))
	}
	if _, err := e.s.Inbox(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"R-p-1", "R-p-2", "R-p-3", "R-p-4"} {
		exec(`UPDATE requirements SET session_repo = ?, session_repo_state = 'active' WHERE id = ?`, "/s/"+id, id)
		exec(`INSERT INTO pull_requests (req_id, number, head_branch, head_sha, state) VALUES (?, 7, ?, 'abc', 'open')`, id, "foreman/"+id)
	}
	for _, id := range []string{"R-p-1", "R-p-2", "R-p-4"} {
		exec(`UPDATE requirements SET dropped_reason = 'test' WHERE id = ?`, id)
	}
	// R-p-3 stays live (not dropped). R-p-4 is dropped with a Run that has not
	// ended: its repo must stay, its PR need not wait.
	exec(`INSERT INTO runs (id, req_id, role, status, spec_version, started_at, dir, config_rev) VALUES ('u1', 'R-p-4', 'coder', 'killing', 1, 't', '/r/u1', 1)`)

	c := &recCleaner{failN: 1} // the first PRClose, that of R-p-1, fails
	clean := func() bool {
		return bpapply.CleanDropped(ctx, db, func(string) bpapply.Cleaner { return c }, func(f string, a ...any) { t.Logf(f, a...) })
	}
	q := func(sql string) string {
		var s string
		e.row(sql, &s)
		return s
	}

	if !clean() {
		t.Fatal("first pass did nothing")
	}
	got := strings.Join(c.calls, " ")
	for _, want := range []string{"repo:/s/R-p-1", "close:R-p-1#7", "repo:/s/R-p-2", "close:R-p-2#7", "branch:R-p-2:foreman/R-p-2", "close:R-p-4#7", "branch:R-p-4:foreman/R-p-4"} {
		if !strings.Contains(got, want) {
			t.Errorf("first pass lacks %q: %s", want, got)
		}
	}
	for _, not := range []string{"branch:R-p-1", "R-p-3", "repo:/s/R-p-4"} {
		if strings.Contains(got, not) {
			t.Errorf("first pass made %q: %s", not, got)
		}
	}
	if s := q(`SELECT state FROM pull_requests WHERE req_id = 'R-p-1'`); s != "open" {
		t.Errorf("R-p-1 PR state %s after a failed close, want open (retry)", s)
	}
	for id, want := range map[string]string{"R-p-1": "released", "R-p-2": "released", "R-p-3": "active", "R-p-4": "active"} {
		if s := q(`SELECT session_repo_state FROM requirements WHERE id = '` + id + `'`); s != want {
			t.Errorf("%s session_repo_state %s, want %s", id, s, want)
		}
	}

	// Second pass: only R-p-1 still has work (its PR), and it now succeeds.
	c.calls = nil
	if !clean() || strings.Join(c.calls, " ") != "close:R-p-1#7 branch:R-p-1:foreman/R-p-1" {
		t.Errorf("second pass calls %v", c.calls)
	}
	// Third pass: everything that can be cleaned is; no calls at all.
	c.calls = nil
	if clean() || len(c.calls) != 0 {
		t.Errorf("third pass did %v, want a no-op", c.calls)
	}
	for id, want := range map[string]string{"R-p-1": "closed", "R-p-2": "closed", "R-p-3": "open", "R-p-4": "closed"} {
		if s := q(`SELECT state FROM pull_requests WHERE req_id = '` + id + `'`); s != want {
			t.Errorf("%s PR state %s, want %s", id, s, want)
		}
	}

	// The Run ends: the repo of R-p-4 goes on the next pass, then it is a no-op.
	exec(`UPDATE runs SET status = 'killed' WHERE id = 'u1'`)
	if !clean() || strings.Join(c.calls, " ") != "repo:/s/R-p-4" {
		t.Errorf("pass after the Run ended: %v", c.calls)
	}
	c.calls = nil
	if clean() || len(c.calls) != 0 {
		t.Errorf("last pass did %v, want a no-op", c.calls)
	}
}
