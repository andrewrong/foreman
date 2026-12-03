package lifecycle

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

func (e *inboxEnv) put(name, id, size string, after ...string) {
	e.t.Helper()
	d := inboxDraft(id, size)
	if after != nil {
		d["after"] = model.AfterOf(after)
	}
	putInbox(e.t, e.home, name, d)
}

func (e *inboxEnv) rejectedReason(name string) string {
	e.t.Helper()
	raw, _ := readLimited(InboxDir(e.home) + "/rejected/" + name + ".err.txt")
	return string(raw)
}

// test:req-after-draft-validation (D-188): a draft's `after` is checked at
// intake: unknown, self, repeated, other-project, dropped and not-yet-submitted
// prerequisites are refused with a reason; a stored `after` is kept; a merged
// or open prerequisite is accepted; a dependent of a size m draft gets no
// planner Run yet.
func TestReqAfterDraftValidation(t *testing.T) {
	e := newInboxEnv(t)
	ctx := context.Background()
	e.put("1.json", "R-p-1", "s")
	e.put("2.json", "R-p-2", "m", "R-p-1")
	e.put("bad-missing.json", "R-p-3", "s", "R-p-99")
	e.put("bad-self.json", "R-p-4", "s", "R-p-4")
	e.put("bad-other.json", "R-p-5", "s", "R-q-1")
	e.put("bad-dup.json", "R-p-6", "s", "R-p-1", "R-p-1")
	if _, err := e.s.Inbox(ctx); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"bad-missing.json": "不存在", "bad-self.json": "itself",
		"bad-other.json": "another project", "bad-dup.json": "twice"} {
		if got := e.rejectedReason(name); !strings.Contains(got, want) {
			t.Errorf("%s rejected with %q, want mention of %q", name, got, want)
		}
	}
	var after, hold string
	e.row(`SELECT after, hold FROM requirements WHERE id = 'R-p-2'`, &after, &hold)
	if after != `[{"req":"R-p-1","until":"merged"}]` || hold != "none" {
		t.Errorf("R-p-2 stored after=%s hold=%s, want [R-p-1] and no hold (planning deferred)", after, hold)
	}
	var planners int
	e.row(`SELECT COUNT(*) FROM runs WHERE req_id = 'R-p-2'`, &planners)
	if planners != 0 {
		t.Errorf("R-p-2 has %d planner Runs before its prerequisite merged", planners)
	}
	if err := e.s.d.Engine.SetAfter(ctx, e.s.d.DB, "R-p-1", nil); err != nil {
		t.Fatal(err)
	}
	e.put("7.json", "R-p-7", "s", "R-p-1")
	if _, err := e.s.Inbox(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE requirements SET dropped_reason = 'x' WHERE id = 'R-p-1'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	e.put("8.json", "R-p-8", "s", "R-p-1")
	if _, err := e.s.Inbox(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.rejectedReason("8.json"); !strings.Contains(got, "已被放弃") {
		t.Errorf("a dropped prerequisite was accepted: %q", got)
	}
}

// test:req-after-inbox-order-and-cycles (D-188): drafts of one inbox pass may
// list each other whatever their file names order (prerequisites are submitted
// first); a cycle among them is refused for every member, and `req after` on a
// stored requirement refuses an edge that closes a cycle.
func TestReqAfterInboxOrderAndCycles(t *testing.T) {
	e := newInboxEnv(t)
	ctx := context.Background()
	e.put("a.json", "R-p-1", "s", "R-p-2") // forward reference
	e.put("b.json", "R-p-2", "s")
	e.put("c.json", "R-p-3", "s", "R-p-4") // cycle
	e.put("d.json", "R-p-4", "s", "R-p-3")
	if _, err := e.s.Inbox(ctx); err != nil {
		t.Fatal(err)
	}
	if got := listDir(t, InboxDir(e.home)+"/done"); got != "a.json,b.json" {
		t.Errorf("done = %q, want a.json,b.json", got)
	}
	for _, n := range []string{"c.json", "d.json"} {
		if got := e.rejectedReason(n); !strings.Contains(got, "cycle") {
			t.Errorf("%s: %q does not name the cycle", n, got)
		}
	}
	// R-p-1 waits for R-p-2: pointing R-p-2 back at R-p-1 closes a cycle.
	if _, err := e.s.AddAfter(ctx, "R-p-2", []string{"R-p-1"}); err == nil || !strings.Contains(err.Error(), "环") {
		t.Errorf("AddAfter closing a cycle: %v", err)
	}
	e.put("e.json", "R-p-5", "s")
	if _, err := e.s.Inbox(ctx); err != nil {
		t.Fatal(err)
	}
	msg, err := e.s.AddAfter(ctx, "R-p-5", []string{"R-p-1", "R-p-1"})
	if err != nil || !strings.Contains(msg, "R-p-1") {
		t.Fatalf("AddAfter = %q, %v", msg, err)
	}
	var after string
	e.row(`SELECT after FROM requirements WHERE id = 'R-p-5'`, &after)
	if after != `[{"req":"R-p-1","until":"merged"}]` {
		t.Errorf("after = %s, want [R-p-1] once", after)
	}
}

// test:req-after-until-deployed-refused (D-188): waiting for a deploy is phase
// 3; a draft that asks for until=deployed is refused with that reason and no
// requirement is created.
func TestReqAfterUntilDeployedRefused(t *testing.T) {
	e := newInboxEnv(t)
	e.put("1.json", "R-p-1", "s")
	d := inboxDraft("R-p-2", "s")
	d["after"] = []map[string]string{{"req": "R-p-1", "until": "deployed"}}
	putInbox(e.t, e.home, "2.json", d)
	if _, err := e.s.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := e.rejectedReason("2.json"); !strings.Contains(got, "phase 3") {
		t.Errorf("rejected with %q, want the phase 3 reason", got)
	}
	var n int
	e.row(`SELECT COUNT(*) FROM requirements WHERE id = 'R-p-2'`, &n)
	if n != 0 {
		t.Errorf("a refused draft created %d requirements", n)
	}
}

// test:req-after-concurrent-add-keeps-graph-acyclic (D-188): `req after add`
// validates and writes in one transaction, so two commands that would close a
// cycle between them (A after B, B after A) cannot both succeed.
func TestReqAfterConcurrentAddKeepsGraphAcyclic(t *testing.T) {
	e := newInboxEnv(t)
	ctx := context.Background()
	const pairs = 25
	for i := 0; i < 2*pairs; i++ {
		e.put(fmt.Sprintf("%02d.json", i), fmt.Sprintf("R-p-%d", i+1), "s")
	}
	if _, err := e.s.Inbox(ctx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < pairs; i++ {
		a, b := fmt.Sprintf("R-p-%d", 2*i+1), fmt.Sprintf("R-p-%d", 2*i+2)
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for k, edge := range [][2]string{{a, b}, {b, a}} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, errs[k] = e.s.AddAfter(ctx, edge[0], []string{edge[1]})
			}()
		}
		wg.Wait()
		if errs[0] == nil && errs[1] == nil {
			t.Fatalf("%s after %s and %s after %s were both accepted: a cycle", a, b, b, a)
		}
	}
}

// test:req-after-concurrent-add-and-remove-keep-both (D-188): `req after rm`
// reads and writes in one transaction, so a concurrent `req after add` is not
// lost: the requirement ends up waiting for exactly the added prerequisite.
func TestReqAfterConcurrentAddAndRemoveKeepBoth(t *testing.T) {
	e := newInboxEnv(t)
	ctx := context.Background()
	const reqs = 30
	e.put("a.json", "R-p-1", "s")
	e.put("b.json", "R-p-2", "s")
	for i := 0; i < reqs; i++ {
		e.put(fmt.Sprintf("x%02d.json", i), fmt.Sprintf("R-p-%d", i+3), "s", "R-p-1")
	}
	if _, err := e.s.Inbox(ctx); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < reqs; i++ {
		id := fmt.Sprintf("R-p-%d", i+3)
		wg.Add(2)
		go func() { defer wg.Done(); _, _ = e.s.RemoveAfter(ctx, id, []string{"R-p-1"}) }()
		go func() { defer wg.Done(); _, _ = e.s.AddAfter(ctx, id, []string{"R-p-2"}) }()
	}
	wg.Wait()
	for i := 0; i < reqs; i++ {
		var after string
		e.row(fmt.Sprintf(`SELECT after FROM requirements WHERE id = 'R-p-%d'`, i+3), &after)
		if after != `[{"req":"R-p-2","until":"merged"}]` {
			t.Errorf("R-p-%d after = %s, want only R-p-2 (the concurrent add was lost)", i+3, after)
		}
	}
}
