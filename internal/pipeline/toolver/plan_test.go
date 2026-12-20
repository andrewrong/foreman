package toolver

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// planEnv is a Planner over real stores and the real lifecycle.Drafts, so a
// filed draft goes through the same validation and state path as the inbox.
type planEnv struct {
	t      *testing.T
	clk    *clock.Fake
	store  *Store
	work   *sqlite.DB
	p      *Planner
	mise   map[string]string // project -> mise.toml at the head; absent = no file
	readEr map[string]error
	served []string
	notes  []string
	submit func(project string, d model.Draft) (string, []string, error)
}

func newPlanEnv(t *testing.T, projects ...string) *planEnv {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC))
	stores, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	e := &planEnv{t: t, clk: clk, store: NewStore(stores.Global, clk), work: stores.Work, served: projects,
		mise: map[string]string{}, readEr: map[string]error{}}
	drafts := lifecycle.New(lifecycle.Deps{DB: stores.Work, Engine: state.NewEngine(clk, state.Config{}), Clock: clk, Home: t.TempDir(),
		L0Env: func(string) validate.LocalEnv {
			return textCheckEnv(t)
		},
		Names:   func() []string { return e.served },
		Resolve: func(id string) (string, bool) { return model.ProjectOf(id), true }})
	e.submit = func(p string, d model.Draft) (string, []string, error) {
		return drafts.SubmitProgram(context.Background(), p, d)
	}
	e.p = New(Deps{Clock: clk, Store: e.store, Projects: func() []string { return e.served },
		ReadMise: func(_ context.Context, project string) ([]byte, bool, error) {
			if err := e.readEr[project]; err != nil {
				return nil, false, err
			}
			s, ok := e.mise[project]
			return []byte(s), ok, nil
		},
		Submit: func(_ context.Context, p string, d model.Draft) (string, []string, error) { return e.submit(p, d) },
		Open:   OpenIn(stores.Work),
		Note:   func(_ context.Context, text string) error { e.notes = append(e.notes, text); return nil }})
	for _, tv := range [][2]string{{"go", "1.27.2"}, {"node", "26.1.0"}, {"pnpm", "11.2.0"}, {"uv", "0.9.5"}} {
		if err := e.store.Set(tv[0], tv[1]); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range projects {
		if err := e.store.SetFollow(p, true); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

// end drops requirement id, which ends it for Open.
// textCheckEnv is the inbox validation environment with the privacy text check.
func textCheckEnv(t *testing.T) validate.LocalEnv {
	return validate.LocalEnv{TextCheck: func(field, text string) []string {
		out, err := privguard.FieldProblems(nil, field, text)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}}
}

func (e *planEnv) end(id string) {
	e.t.Helper()
	e.exec(`UPDATE requirements SET dropped_reason = 'done' WHERE id = ?`, id)
}

func (e *planEnv) run() error {
	e.t.Helper()
	return e.p.Run(context.Background())
}

// reqs are the requirement ids of project p, oldest first.
func (e *planEnv) reqs(p string) []string {
	e.t.Helper()
	var ids []string
	err := e.work.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT id FROM requirements WHERE substr(id, 1, ?) = ? ORDER BY CAST(substr(id, ?) AS INTEGER)`, len(p)+3, "R-"+p+"-", len(p)+4)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return ids
}

func (e *planEnv) spec(id string) model.Spec {
	e.t.Helper()
	var raw string
	err := e.work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT spec FROM requirements WHERE id = ?`, id).Scan(&raw)
	})
	if err != nil {
		e.t.Fatal(err)
	}
	var s model.Spec
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		e.t.Fatal(err)
	}
	return s
}

func miseWith(pins ...string) string {
	return "[tools]\n" + strings.Join(pins, "\n") + "\n"
}

// test:toolver-files-one-requirement (D-535): a following, served project whose
// mise.toml differs gets ONE requirement covering every differing tool; the
// owner's other projects (not following, undecided, no mise.toml) get nothing.
// What the coder receives is checked: the tools and versions, the rules for the
// other pins and the offline acceptance command.
func TestToolverFilesOneRequirement(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t, "a", "ok", "off", "none")
	e.served = append(e.served, "new") // served but undecided
	e.mise["a"] = miseWith(`go = "1.26.10"`, `node = "24"`, `pnpm = "11.2.0"`, `bun = "1.3.0"`)
	e.mise["ok"] = miseWith(`go = "1.27.2"`)
	e.mise["off"] = miseWith(`go = "1.20"`)
	if err := e.store.SetFollow("off", false); err != nil {
		t.Fatal(err)
	}
	e.mise["new"] = miseWith(`go = "1.20"`)
	if err := e.run(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"ok", "off", "none", "new"} {
		if ids := e.reqs(p); len(ids) != 0 {
			t.Fatalf("project %s got requirements %v, want none", p, ids)
		}
	}
	ids := e.reqs("a")
	if len(ids) != 1 {
		t.Fatalf("project a got %v, want exactly one requirement", ids)
	}
	s := e.spec(ids[0])
	all := s.Title + "\n" + s.Goal + "\n" + strings.Join(s.Change, "\n") + "\n" + strings.Join(s.Hints, "\n") + "\n" + strings.Join(s.Boundaries, "\n")
	for _, want := range []string{"go", "1.26.10", "1.27.2", "node", "26.1.0", "mise.toml", ".github", "D-436", "digest", ".nvmrc", "packageManager", "go.mod", "Dockerfile"} {
		if !strings.Contains(all, want) {
			t.Errorf("requirement text lacks %q:\n%s", want, all)
		}
	}
	// D-555: the boundary limits edits under .github and puts the owner's approval at
	// merge; it does not make approval a precondition the reviewer would enforce.
	bounds := strings.Join(s.Boundaries, "\n")
	if !strings.Contains(bounds, "at merge") || strings.Contains(bounds, "need the owner's approval") {
		t.Errorf("boundaries do not put the owner's approval at merge:\n%s", bounds)
	}
	if strings.Contains(all, "pnpm") || strings.Contains(all, "bun") {
		t.Errorf("an equal or undeclared tool is in the requirement:\n%s", all)
	}
	if len(s.Outcome) < 1 || s.Outcome[0].Verify != model.VerifyCommand || !s.Outcome[0].SandboxOK {
		t.Fatalf("outcome[0] = %+v, want a sandbox_ok command", s.Outcome)
	}
	// The command is deterministic and offline: it fails on the project's
	// current mise.toml and passes once mise.toml holds the table values.
	dir := t.TempDir()
	check := func(content string) error {
		if err := os.WriteFile(filepath.Join(dir, "mise.toml"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", "-c", s.Outcome[0].VerifyDetail)
		cmd.Dir = dir
		return cmd.Run()
	}
	if check(e.mise["a"]) == nil {
		t.Fatalf("acceptance command passes on the old mise.toml: %s", s.Outcome[0].VerifyDetail)
	}
	if err := check(miseWith(`go = "1.27.2"`, `node = "26.1.0"`, `pnpm = "11.2.0"`)); err != nil {
		t.Fatalf("acceptance command fails on a mise.toml with the table values: %v\n%s", err, s.Outcome[0].VerifyDetail)
	}
	if check(miseWith(`go = "1.27.2"`, `node = "26"`)) == nil {
		t.Fatal("acceptance command accepts a prefix for node")
	}
}

// test:toolver-draft-passes-inbox-validation (D-535): the draft passes the same
// validation as an owner's draft, for one tool and for every tool in the table.
func TestToolverDraftPassesInboxValidation(t *testing.T) {
	t.Parallel()
	var many []Diff
	for _, tool := range Tools() {
		many = append(many, Diff{Tool: tool, Key: tool, Have: "1.0", Want: "2.3.4-rc.1+build"})
	}
	env := textCheckEnv(t)
	for name, diffs := range map[string][]Diff{"one": many[:1], "all": many, "backend key": {{Tool: "golangci-lint", Key: "aqua:golangci/golangci-lint", Have: "2.0", Want: "2.1.0"}}} {
		d := NewDraft(diffs)
		d.ReqID = "R-p-1"
		if problems, _, _ := validate.DraftFor(d, env); len(problems) > 0 {
			t.Errorf("%s: draft rejected: %v", name, problems)
		}
	}
}

// test:toolver-go-node-immediate-others-weekly (D-535): a go or node difference
// is filed at once, even right after another requirement; differences only in
// other tools wait for 7 days since the project's last tool requirement; the
// go/node requirement carries the other differences along.
func TestToolverGoNodeImmediateOthersWeekly(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t, "p")
	e.mise["p"] = miseWith(`pnpm = "11.0.0"`)
	if err := e.run(); err != nil {
		t.Fatal(err)
	}
	first := e.reqs("p")
	if len(first) != 1 { // nothing filed before: the weekly batch may go at once
		t.Fatalf("first other-only difference: %v", first)
	}
	e.end(first[0])
	e.clk.Advance(48 * time.Hour)
	if err := e.store.Set("uv", "0.9.6"); err != nil {
		t.Fatal(err)
	}
	e.mise["p"] = miseWith(`pnpm = "11.0.0"`, `uv = "0.9.0"`)
	if err := e.run(); err != nil {
		t.Fatal(err)
	}
	if got := e.reqs("p"); len(got) != 1 {
		t.Fatalf("another other-only difference 2 days later was filed: %v", got)
	}
	// go changes: filed at once, with the waiting pnpm and uv differences along.
	if err := e.store.Set("go", "1.27.3"); err != nil {
		t.Fatal(err)
	}
	e.mise["p"] = miseWith(`go = "1.27.2"`, `pnpm = "11.0.0"`, `uv = "0.9.0"`)
	if err := e.run(); err != nil {
		t.Fatal(err)
	}
	got := e.reqs("p")
	if len(got) != 2 {
		t.Fatalf("go difference not filed at once: %v", got)
	}
	s := e.spec(got[1])
	txt := s.Title + s.Goal + strings.Join(s.Change, " ") + s.Outcome[0].EARS + s.Outcome[0].VerifyDetail
	for _, want := range []string{"go", "1.27.3", "pnpm", "11.2.0", "uv", "0.9.6"} {
		if !strings.Contains(txt, want) {
			t.Errorf("go requirement does not carry %q:\n%s", want, txt)
		}
	}
	// that requirement counts as the project's last one: a later other-only
	// difference waits 7 days from it.
	e.end(got[1])
	e.clk.Advance(5 * 24 * time.Hour)
	if err := e.store.Set("bun", "1.3.1"); err != nil { // a tool the table has but mise.toml lacks: never added
		t.Fatal(err)
	}
	if err := e.store.Set("pnpm", "11.3.0"); err != nil {
		t.Fatal(err)
	}
	e.mise["p"] = miseWith(`go = "1.27.3"`, `pnpm = "11.2.0"`, `uv = "0.9.6"`)
	if err := e.run(); err != nil {
		t.Fatal(err)
	}
	if got := e.reqs("p"); len(got) != 2 {
		t.Fatalf("other-only difference 5 days after the last requirement was filed: %v", got)
	}
	e.clk.Advance(2*24*time.Hour + time.Minute)
	if err := e.run(); err != nil {
		t.Fatal(err)
	}
	got = e.reqs("p")
	if len(got) != 3 {
		t.Fatalf("other-only difference after 7 days: %v", got)
	}
	if s := e.spec(got[2]); strings.Contains(s.Outcome[0].VerifyDetail, "bun") || !strings.Contains(s.Outcome[0].VerifyDetail, "11.3.0") {
		t.Fatalf("command %q", s.Outcome[0].VerifyDetail)
	}
}

// test:toolver-one-open-requirement (D-535): never two open tool requirements
// for a project; a table change while one is open waits until it ends, then the
// comparison is made again against the new table.
func TestToolverOneOpenRequirement(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t, "p")
	e.mise["p"] = miseWith(`go = "1.20"`)
	for i := 0; i < 3; i++ {
		if err := e.run(); err != nil {
			t.Fatal(err)
		}
		e.clk.Advance(time.Hour)
	}
	first := e.reqs("p")
	if len(first) != 1 {
		t.Fatalf("the open requirement was filed again: %v", first)
	}
	if err := e.store.Set("go", "1.27.4"); err != nil { // table changes while it is open
		t.Fatal(err)
	}
	if err := e.run(); err != nil {
		t.Fatal(err)
	}
	if got := e.reqs("p"); len(got) != 1 {
		t.Fatalf("a new target was filed while one requirement is open: %v", got)
	}
	e.end(first[0])
	e.mise["p"] = miseWith(`go = "1.27.2"`) // what the first one merged
	if err := e.run(); err != nil {
		t.Fatal(err)
	}
	got := e.reqs("p")
	if len(got) != 2 || !strings.Contains(e.spec(got[1]).Outcome[0].VerifyDetail, "1.27.4") {
		t.Fatalf("after it ended the new table value is not requested: %v", got)
	}
}

// test:toolver-refile-limit (D-535): a failed or dropped requirement for the
// same target set is refiled at most twice more, at least 24 h apart; then it
// stops, with one note for the main window, until the target set changes.
func TestToolverRefileLimit(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t, "p")
	e.mise["p"] = miseWith(`go = "1.20"`)
	file := func(want int) {
		t.Helper()
		if err := e.run(); err != nil {
			t.Fatal(err)
		}
		if got := e.reqs("p"); len(got) != want {
			t.Fatalf("requirements = %v, want %d", got, want)
		}
	}
	file(1)
	e.end(e.reqs("p")[0])
	e.clk.Advance(time.Hour)
	file(1) // 1 h after it was filed: the 24 h run from the filing
	e.clk.Advance(24 * time.Hour)
	file(2)
	e.end(e.reqs("p")[1])
	e.clk.Advance(23 * time.Hour)
	file(2)
	e.clk.Advance(time.Hour)
	file(3)
	e.end(e.reqs("p")[2])
	e.clk.Advance(48 * time.Hour)
	if len(e.notes) != 0 {
		t.Fatalf("note before the limit: %v", e.notes)
	}
	file(3) // the third failure: stop
	file(3)
	e.clk.Advance(30 * 24 * time.Hour)
	file(3)
	if len(e.notes) != 1 || !strings.Contains(e.notes[0], "p") || !strings.Contains(e.notes[0], "1.27.2") {
		t.Fatalf("notes = %q, want one note naming the project and the target", e.notes)
	}
	if err := e.store.Set("go", "1.27.5"); err != nil { // the target set changes: try again
		t.Fatal(err)
	}
	file(4)
}

// test:toolver-failure-isolated (D-535): a project whose mise.toml cannot be read
// or parsed does not hold up the others; Run reports it.
func TestToolverFailureIsolated(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t, "a", "b", "c")
	e.readEr["a"] = fmt.Errorf("mirror down")
	e.mise["b"] = "[tools\n"
	e.mise["c"] = miseWith(`go = "1.20"`)
	err := e.run()
	if err == nil || !strings.Contains(err.Error(), "a") || !strings.Contains(err.Error(), "b") {
		t.Fatalf("Run error = %v, want it to name the failing projects", err)
	}
	if got := e.reqs("c"); len(got) != 1 {
		t.Fatalf("project c got %v although a and b failed", got)
	}
}

// test:toolver-orphan-requirement (D-537): a requirement that was submitted but
// never recorded (a crash between the two) is still an unfinished tool
// requirement, so the next run files no second one and, once it ends, compares
// again.
func TestToolverOrphanRequirement(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t, "p")
	e.mise["p"] = miseWith(`go = "1.20"`)
	diffs, err := Compare([]byte(e.mise["p"]), map[string]string{"go": "1.27.2"})
	if err != nil {
		t.Fatal(err)
	}
	id, problems, err := e.submit("p", NewDraft(diffs)) // submitted, never recorded
	if err != nil || len(problems) != 0 {
		t.Fatal(err, problems)
	}
	for i := 0; i < 2; i++ {
		if err := e.run(); err != nil {
			t.Fatal(err)
		}
	}
	if got := e.reqs("p"); len(got) != 1 {
		t.Fatalf("a second requirement was filed next to the unrecorded one: %v", got)
	}
	e.end(id)
	if err := e.run(); err != nil {
		t.Fatal(err)
	}
	if got := e.reqs("p"); len(got) != 2 {
		t.Fatalf("after it ended the difference is not filed again: %v", got)
	}
}
