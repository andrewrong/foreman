package draft

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// submitEnv is a home serving project foreman, with a work.db and the daemon's
// own inbox over it.
type submitEnv struct {
	t     *testing.T
	home  string
	db    *sqlite.DB
	inbox *lifecycle.Drafts
}

func newSubmitEnv(t *testing.T) *submitEnv {
	t.Helper()
	wiringHome(t, plainProjectTOML)
	home := os.Getenv("FOREMAN_HOME")
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	stores, err := sqlite.Open(context.Background(), filepath.Join(home, "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	return &submitEnv{t: t, home: home, db: stores.Work, inbox: lifecycle.New(lifecycle.Deps{
		DB: stores.Work, Engine: state.NewEngine(clk, state.Config{}), Clock: clk, Home: home,
		Names:   func() []string { return []string{"foreman"} },
		Resolve: func(id string) (string, bool) { return "foreman", model.ProjectOf(id) == "foreman" }})}
}

// draft is a valid draft file for reqID touching modules, after the given ids.
func (e *submitEnv) draft(reqID string, modules []string, after ...string) string {
	e.t.Helper()
	m := skillExample(e.t, "example-draft.json")
	m["req_id"] = reqID
	cur := []any{}
	for _, mod := range modules {
		cur = append(cur, map[string]any{"module": mod})
	}
	m["spec"].(map[string]any)["current"] = cur
	for _, o := range m["spec"].(map[string]any)["outcome"].([]any) {
		if o := o.(map[string]any); o["verify"] == "command" {
			o["verify_detail"] = "true"
		}
	}
	edges := []any{}
	for _, id := range after {
		edges = append(edges, map[string]any{"req": id})
	}
	m["after"] = edges
	return writeDraft(e.t, e.t.TempDir(), "draft.json", m)
}

func (e *submitEnv) submit(file string) (int, string) {
	var out, errb bytes.Buffer
	code := Run(os.Getenv("FOREMAN_HOME"), newAccFake(e.t).acc, []string{"submit", file}, &out, &errb)
	return code, out.String() + errb.String()
}

// accept submits the draft and lets the daemon's inbox take it.
func (e *submitEnv) accept(reqID string, modules ...string) {
	e.t.Helper()
	if code, out := e.submit(e.draft(reqID, modules)); code != 0 {
		e.t.Fatalf("submit %s: code %d, %q", reqID, code, out)
	}
	if _, err := e.inbox.Inbox(context.Background()); err != nil {
		e.t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.home, "inbox", "done", reqID+".json")); err != nil {
		e.t.Fatalf("%s not accepted by the inbox: %v", reqID, err)
	}
}

func (e *submitEnv) exec(q string) {
	e.t.Helper()
	if err := e.db.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(q)
		return err
	}); err != nil {
		e.t.Fatal(err)
	}
}

// pending lists the names in the inbox itself, dot files included.
func (e *submitEnv) pending() []string {
	e.t.Helper()
	es, err := os.ReadDir(filepath.Join(e.home, "inbox"))
	if err != nil && !os.IsNotExist(err) {
		e.t.Fatal(err)
	}
	var names []string
	for _, en := range es {
		if !en.IsDir() {
			names = append(names, en.Name())
		}
	}
	return names
}

func (e *submitEnv) read(name string) []byte {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.home, "inbox", name))
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

// test:draft-submit-delivers-to-the-inbox (D-372).
func TestDraftSubmitDeliversToTheInbox(t *testing.T) {
	e := newSubmitEnv(t)
	file := e.draft("R-foreman-1", []string{"internal/api"})
	code, out := e.submit(file)
	if code != 0 || !strings.Contains(out, "R-foreman-1.json") {
		t.Fatalf("code %d, %q", code, out)
	}
	if got := e.pending(); !slices.Equal(got, []string{"R-foreman-1.json"}) {
		t.Fatalf("inbox holds %v", got)
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(e.read("R-foreman-1.json"), want) {
		t.Fatal("delivered content differs from the draft")
	}
	if _, err := e.inbox.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := e.db.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT status FROM requirements WHERE id = 'R-foreman-1'`).Scan(&status)
	}); err != nil || status != "submitted" {
		t.Fatalf("status %q, %v", status, err)
	}
}

// test:draft-submit-validates-like-draft-check (D-372).
func TestDraftSubmitValidatesLikeDraftCheck(t *testing.T) {
	e := newSubmitEnv(t)
	code, out := e.submit(e.draft("R-foreman-1", nil, "R-foreman-99"))
	if code != 1 || !strings.Contains(out, "R-foreman-99") || !strings.Contains(out, "hint:") {
		t.Fatalf("code %d, %q", code, out)
	}
	if got := e.pending(); len(got) != 0 {
		t.Fatalf("an invalid draft was delivered: %v", got)
	}
}

// test:draft-submit-never-replaces (D-372): of many submits of one id exactly
// one delivers, whole, and no temporary file is left.
func TestDraftSubmitNeverReplaces(t *testing.T) {
	e := newSubmitEnv(t)
	files := make([]string, 8)
	for i := range files {
		files[i] = e.draft("R-foreman-1", []string{"internal/m" + string(rune('a'+i))})
	}
	codes, outs := make([]int, len(files)), make([]string, len(files))
	var wg sync.WaitGroup
	for i := range files {
		wg.Go(func() { codes[i], outs[i] = e.submit(files[i]) })
	}
	wg.Wait()
	winner := -1
	for i, c := range codes {
		switch {
		case c == 0 && winner < 0:
			winner = i
		case c == 0:
			t.Fatalf("two submits delivered: %v", codes)
		case c != 1 || !strings.Contains(outs[i], "already pending"):
			t.Fatalf("loser %d: code %d, %q", i, c, outs[i])
		}
	}
	if winner < 0 {
		t.Fatalf("nobody delivered: %q", outs)
	}
	if got := e.pending(); !slices.Equal(got, []string{"R-foreman-1.json"}) {
		t.Fatalf("inbox holds %v", got)
	}
	want, err := os.ReadFile(files[winner])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(e.read("R-foreman-1.json"), want) {
		t.Fatal("the delivered file is not the winner's draft")
	}
}

// test:draft-submit-refuses-a-pending-id (D-372): under any file name.
func TestDraftSubmitRefusesAPendingId(t *testing.T) {
	e := newSubmitEnv(t)
	raw, err := os.ReadFile(e.draft("R-foreman-1", nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(e.home, "inbox"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.home, "inbox", "by-hand.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := e.submit(e.draft("R-foreman-1", nil))
	if code != 1 || !strings.Contains(out, "already pending") || !strings.Contains(out, "by-hand.json") {
		t.Fatalf("code %d, %q", code, out)
	}
	if got := e.pending(); !slices.Equal(got, []string{"by-hand.json"}) {
		t.Fatalf("inbox holds %v", got)
	}
}

// test:draft-submit-refuses-a-used-id (D-372).
func TestDraftSubmitRefusesAUsedId(t *testing.T) {
	e := newSubmitEnv(t)
	e.accept("R-foreman-1")
	code, out := e.submit(e.draft("R-foreman-1", nil))
	if code != 1 || !strings.Contains(out, "already used") {
		t.Fatalf("code %d, %q", code, out)
	}
	if got := e.pending(); len(got) != 0 {
		t.Fatalf("inbox holds %v", got)
	}
}

// test:draft-submit-reuses-a-rejected-id (D-372).
func TestDraftSubmitReusesARejectedId(t *testing.T) {
	e := newSubmitEnv(t)
	if err := os.MkdirAll(filepath.Join(e.home, "inbox"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.home, "inbox", "R-foreman-1.json"), []byte(`{"req_id":"R-foreman-1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.inbox.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.home, "inbox", "rejected", "R-foreman-1.json")); err != nil {
		t.Fatal(err)
	}
	e.accept("R-foreman-1")
}

// test:draft-submit-refuses-unusable-input (D-372): an id that is no file name,
// a file the inbox would ignore for its size, no home.
func TestDraftSubmitRefusesUnusableInput(t *testing.T) {
	e := newSubmitEnv(t)
	// With one project an id without its prefix would pass the inbox's rule.
	if code, out := e.submit(e.draft("../escape", nil)); code == 0 {
		t.Fatalf("a path as req_id: code %d, %q", code, out)
	}
	if _, err := os.Stat(filepath.Join(e.home, "escape.json")); err == nil {
		t.Fatal("written outside the inbox")
	}
	file := e.draft("R-foreman-1", nil)
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	big := append(raw, bytes.Repeat([]byte(" "), lifecycle.InboxMaxBytes)...)
	if err := os.WriteFile(file, big, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := e.submit(file); code != 1 || !strings.Contains(out, "bytes") {
		t.Fatalf("oversize: code %d, %q", code, out)
	}
	if got := e.pending(); len(got) != 0 {
		t.Fatalf("inbox holds %v", got)
	}
	small := e.draft("R-foreman-1", nil)
	t.Setenv("FOREMAN_HOME", "")
	if code, out := e.submit(small); code == 0 || !strings.Contains(out, "FOREMAN_HOME") {
		t.Fatalf("no home: code %d, %q", code, out)
	}
	var out, errb bytes.Buffer
	if code := Run("", newAccFake(t).acc, []string{"submit"}, &out, &errb); code != 2 || !strings.Contains(errb.String(), "draft submit <file>") {
		t.Fatalf("usage: code %d, %q", code, errb.String())
	}
}

// test:draft-check-warns-module-overlap (D-372): an unfinished requirement of
// the project on the same module, without after; never a different exit code.
func TestDraftCheckWarnsModuleOverlap(t *testing.T) {
	e := newSubmitEnv(t)
	e.accept("R-foreman-1", "internal/api")
	next := e.draft("R-foreman-2", []string{"internal/api/summary"})
	code, out, _ := draftCheck(t, next)
	if code != 0 || !strings.Contains(out, ": ok") {
		t.Fatalf("a warning must not block: code %d, %q", code, out)
	}
	for _, want := range []string{"warning:", "R-foreman-1", "internal/api/summary", "after"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q: %q", want, out)
		}
	}
	if code, out := e.submit(next); code != 0 || !strings.Contains(out, "warning:") {
		t.Errorf("submit warns and delivers: code %d, %q", code, out)
	}

	quiet := func(name, file string) {
		t.Helper()
		if code, out, _ := draftCheck(t, file); code != 0 || strings.Contains(out, "warning") {
			t.Errorf("%s: code %d, %q", name, code, out)
		}
	}
	if err := os.Remove(filepath.Join(e.home, "inbox", "R-foreman-2.json")); err != nil {
		t.Fatal(err)
	}
	quiet("after names it", e.draft("R-foreman-2", []string{"internal/api"}, "R-foreman-1"))
	quiet("other module", e.draft("R-foreman-2", []string{"internal/apiclient"}))
	again := e.draft("R-foreman-2", []string{"internal/api"})
	e.exec(`UPDATE requirements SET dropped_reason = 'no' WHERE id = 'R-foreman-1'`)
	quiet("dropped", again)
	e.exec(`UPDATE requirements SET dropped_reason = NULL WHERE id = 'R-foreman-1'`)
	e.exec(`INSERT INTO pull_requests (req_id, head_branch, state) VALUES ('R-foreman-1', 'foreman/R-foreman-1', 'merged')`)
	quiet("merged", again)
}

// A new module is named only in the accepted draft's single_step.touches
// (spec.current may be empty), which no table stores.
func TestDraftCheckWarnsOverlapWithAcceptedTouches(t *testing.T) {
	e := newSubmitEnv(t)
	m := skillExample(t, "example-single-step.json")
	m["req_id"] = "R-foreman-1"
	m["spec"].(map[string]any)["current"] = []any{}
	m["single_step"].(map[string]any)["touches"] = []any{"internal/report"}
	for _, o := range m["spec"].(map[string]any)["outcome"].([]any) {
		if o := o.(map[string]any); o["verify"] == "command" {
			o["verify_detail"] = "true"
		}
	}
	if code, out := e.submit(writeDraft(t, t.TempDir(), "s.json", m)); code != 0 {
		t.Fatalf("code %d, %q", code, out)
	}
	if _, err := e.inbox.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, out, _ := draftCheck(t, e.draft("R-foreman-2", []string{"internal/report"}))
	if !strings.Contains(out, "warning:") || !strings.Contains(out, "R-foreman-1") || !strings.Contains(out, "internal/report") {
		t.Fatalf("%q", out)
	}
}

// test:draft-check-warns-pending-overlap (D-372): drafts still in the inbox.
func TestDraftCheckWarnsPendingOverlap(t *testing.T) {
	e := newSubmitEnv(t)
	if code, out := e.submit(e.draft("R-foreman-1", []string{"internal/api"})); code != 0 {
		t.Fatalf("code %d, %q", code, out)
	}
	code, out, _ := draftCheck(t, e.draft("R-foreman-2", []string{"internal/api"}))
	for _, want := range []string{"warning:", "R-foreman-1", "internal/api", "pending in the inbox"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("code %d, output lacks %q: %q", code, want, out)
		}
	}
	// A draft never overlaps itself.
	if _, out, _ := draftCheck(t, e.draft("R-foreman-1", []string{"internal/api"})); strings.Contains(out, "warning") {
		t.Errorf("self overlap: %q", out)
	}
}
