package lifecycle

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// inboxDraft is a valid draft.json (protocol-intake.yaml small_ready) as a map,
// so a test can break one field at a time.
func inboxDraft(reqID, size string) map[string]any {
	d := map[string]any{"schema_version": 1, "req_id": reqID, "size": size, "ready": true, "kind": "behavior", "layers": []string{"compute"}, "est_lines": 100,
		"spec": map[string]any{"title": "add Min", "goal": "Package calc gains Min.", "current": []any{},
			"change": []any{"calc/calc.go"},
			"outcome": []any{map[string]any{"id": "A1", "ears": "当调用 Min(2, 3) 时，系统应当返回 2",
				"verify": "test", "verify_detail": "go test ./calc/... runs TestMin", "sandbox_ok": true}}}}
	if size == "s" {
		d["single_step"] = map[string]any{"goal": "add func Min to calc", "acceptance": []any{"A1"}, "touches": []any{"calc"}}
	}
	return d
}

func putInbox(t *testing.T, home, name string, body any) {
	t.Helper()
	raw, ok := body.([]byte)
	if !ok {
		var err error
		if raw, err = json.MarshalIndent(body, "", "  "); err != nil {
			t.Fatal(err)
		}
	}
	dir := InboxDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func listDir(t *testing.T, dir string) string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	return strings.Join(names, ",")
}

// inboxEnv is Drafts over real stores and an empty home, serving project p.
type inboxEnv struct {
	t    *testing.T
	s    *Drafts
	home string
}

func newInboxEnv(t *testing.T) *inboxEnv {
	t.Helper()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	stores, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	home := t.TempDir()
	s := New(Deps{DB: stores.Work, Engine: state.NewEngine(clk, state.Config{}), Clock: clk, Home: home,
		L0Env: func(string) validate.LocalEnv {
			return validate.LocalEnv{TextCheck: func(field, text string) []string {
				out, err := privguard.FieldProblems(nil, field, text)
				if err != nil {
					t.Fatal(err)
				}
				return out
			}}
		},
		Names:   func() []string { return []string{"p"} },
		Resolve: func(id string) (string, bool) { return "p", model.ProjectOf(id) == "p" }})
	return &inboxEnv{t: t, s: s, home: home}
}

func (e *inboxEnv) row(q string, dst ...any) {
	e.t.Helper()
	err := e.s.d.DB.Read(context.Background(), func(tx *sql.Tx) error { return tx.QueryRow(q).Scan(dst...) })
	if err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
}

// A size-s and a size-m draft each become a submitted blueprint requirement with
// no steps and no planner run (D-220, D-260); both files end in inbox/done/ and
// the inbox is empty (D-092).
func TestInboxSubmitsRequirement(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	ctx := context.Background()
	putInbox(t, e.home, "min.json", inboxDraft("R-p-1", "s"))
	if handled, err := e.s.Inbox(ctx); err != nil || !handled {
		t.Fatalf("inbox = %v, %v, want handled", handled, err)
	}
	var status, size, hold, kind, source, prio, branch, flow string
	e.row(`SELECT status, size, hold, kind, source, priority, branch, flow FROM requirements WHERE id = 'R-p-1'`, &status, &size, &hold, &kind, &source, &prio, &branch, &flow)
	if status != "submitted" || size != "s" || hold != "none" || kind != "feature" || source != "owner" || prio != "P2" || branch != "foreman/R-p-1" || flow != "blueprint" {
		t.Errorf("requirement row: %s %s %s %s %s %s %s %s", status, size, hold, kind, source, prio, branch, flow)
	}
	var n int
	e.row(`SELECT COUNT(*) FROM steps WHERE req_id = 'R-p-1'`, &n)
	if n != 0 {
		t.Fatalf("%d steps, want none: a blueprint requirement has no steps", n)
	}

	e = newInboxEnv(t)
	putInbox(t, e.home, "plan.json", inboxDraft("R-p-2", "m"))
	if handled, err := e.s.Inbox(ctx); err != nil || !handled {
		t.Fatalf("inbox = %v, %v, want handled", handled, err)
	}
	var planners int
	e.row(`SELECT status, size, hold, flow FROM requirements WHERE id = 'R-p-2'`, &status, &size, &hold, &flow)
	e.row(`SELECT COUNT(*) FROM runs WHERE req_id = 'R-p-2' AND role = 'planner'`, &planners)
	if status != "submitted" || size != "m" || hold != "none" || planners != 0 || flow != "blueprint" {
		t.Errorf("size m requirement: %s %s hold %s flow %s with %d planner Runs", status, size, hold, flow, planners)
	}
	e.row(`SELECT COUNT(*) FROM steps WHERE req_id = 'R-p-2'`, &n)
	if n != 0 {
		t.Errorf("size m requirement has %d steps, want none", n)
	}
	if got := listDir(t, InboxDir(e.home)); got != "done" {
		t.Errorf("inbox holds %v, want only done/", got)
	}
	if got := listDir(t, filepath.Join(InboxDir(e.home), "done")); got != "plan.json" {
		t.Errorf("done/ holds %v, want plan.json", got)
	}
}

// A draft that breaks the rules is moved to rejected/ with every reason in a
// same-name .err.txt, nothing is stored, and an already used req_id is one of
// the reasons. Links, directories, dot files and oversized files are left alone.
func TestInboxRejectsInvalidDrafts(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	ctx := context.Background()
	home := e.home
	putInbox(t, home, "first.json", inboxDraft("R-p-1", "s"))
	if _, err := e.s.Inbox(ctx); err != nil {
		t.Fatal(err)
	}

	broken := inboxDraft("R-p-3", "s")
	broken["ready"] = false
	broken["open_questions"] = []any{"which module?"}
	delete(broken, "single_step")
	broken["spec"].(map[string]any)["outcome"] = []any{}
	wrongStep := inboxDraft("R-p-4", "s")
	wrongStep["single_step"] = map[string]any{"goal": "x", "acceptance": []any{"A9"}, "touches": []any{}}
	cases := map[string]struct {
		body any
		want []string
	}{
		"dup.json":     {inboxDraft("R-p-1", "s"), []string{"already used"}},
		"foreign.json": {inboxDraft("R-other-1", "s"), []string{`must start with "R-p-"`}},
		"garbage.json": {[]byte("{not json"), []string{"draft.json:"}},
		"unknown.json": {[]byte(`{"schema_version":1,"surprise":true}`), []string{"surprise"}},
		"broken.json":  {broken, []string{"ready: must be true", "open_questions", "single_step: required", "outcome"}},
		"step.json":    {wrongStep, []string{`"A9" is not an id`, "single_step.touches"}},
	}
	for name, c := range cases {
		putInbox(t, home, name, c.body)
	}
	// Not drafts the inbox may touch.
	dir := InboxDir(home)
	outside := filepath.Join(t.TempDir(), "elsewhere.json")
	raw, _ := json.Marshal(inboxDraft("R-p-7", "s"))
	if err := os.WriteFile(outside, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "subdir.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	big := inboxDraft("R-p-8", "s")
	big["pad"] = strings.Repeat("x", InboxMaxBytes)
	putInbox(t, home, "big.json", big)
	putInbox(t, home, ".hidden.json", inboxDraft("R-p-9", "s"))

	if _, err := e.s.Inbox(ctx); err != nil {
		t.Fatal(err)
	}
	for name, c := range cases {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			t.Errorf("%s is still in the inbox", name)
		}
		if _, err := os.Lstat(filepath.Join(dir, "rejected", name)); err != nil {
			t.Errorf("%s is not in rejected/: %v", name, err)
		}
		reasons, err := os.ReadFile(filepath.Join(dir, "rejected", name+".err.txt"))
		if err != nil {
			t.Errorf("%s has no .err.txt: %v", name, err)
		}
		for _, w := range c.want {
			if !strings.Contains(string(reasons), w) {
				t.Errorf("%s.err.txt lacks %q:\n%s", name, w, reasons)
			}
		}
	}
	for _, name := range []string{"link.json", "subdir.json", "big.json", ".hidden.json"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s was not left in the inbox: %v", name, err)
		}
	}
	var n int
	e.row(`SELECT COUNT(*) FROM requirements`, &n)
	if n != 1 {
		t.Errorf("%d requirements stored, want only R-p-1", n)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("the file behind the link was touched: %v", err)
	}
}

// D-234: a draft that is accepted into requirements leaves no pending draft
// row behind, whichever way it is submitted.
func TestAcceptedDraftLeavesNoPendingRow(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	ctx := context.Background()
	id, err := e.s.IntakeNew(ctx, "p")
	if err != nil {
		t.Fatal(err)
	}
	var n int
	e.row(`SELECT COUNT(*) FROM intake_drafts WHERE req_id = '`+id+`'`, &n)
	if n != 1 {
		t.Fatalf("draft rows before = %d, want 1", n)
	}
	raw, err := json.Marshal(inboxDraft(id, "s"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := validate.DecodeDraft(raw)
	if err != nil {
		t.Fatal(err)
	}
	problems, req, steps := validate.Draft(d)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	// IntakeSubmit's call: the draft's own row exists, the requirement is upserted
	if err := e.s.d.Engine.SubmitRequirement(ctx, e.s.d.DB, req, steps); err != nil {
		t.Fatal(err)
	}
	var status string
	e.row(`SELECT status FROM requirements WHERE id = '`+id+`'`, &status)
	e.row(`SELECT COUNT(*) FROM intake_drafts WHERE req_id = '`+id+`'`, &n)
	if status != "submitted" || n != 0 {
		t.Fatalf("status %s, draft rows %d, want submitted and 0", status, n)
	}
}

// test:program-draft-skips-private-scan (D-649): a requirement the program
// makes quotes CI logs and is not refused by the full-text scan.
func TestProgramDraftSkipsPrivateScan(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	env := e.s.d.L0Env
	e.s.d.L0Env = func(p string) validate.LocalEnv {
		l := env(p)
		l.PrivacyCheck = func([]validate.DraftText) []string { return []string{"refused"} }
		return l
	}
	raw, err := json.Marshal(inboxDraft("R-p-1", "s"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := validate.DecodeDraft(raw)
	if err != nil {
		t.Fatal(err)
	}
	id, problems, err := e.s.SubmitProgram(context.Background(), "p", d)
	if err != nil || len(problems) > 0 || id == "" {
		t.Fatalf("submit = %q, %v, %v", id, problems, err)
	}
}
