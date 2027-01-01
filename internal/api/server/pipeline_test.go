package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

func pipeNow() time.Time { return time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC) }

// bpReq inserts a blueprint requirement whose Machine JSON is bp.
func bpReq(t *testing.T, db *sqlite.DB, id, title, bp string) {
	t.Helper()
	bpReqHold(t, db, id, title, bp, model.HoldNone)
}

// bpReqHold is bpReq with a hold, written by the insert (C-01: the hold column
// is only written through the state package).
func bpReqHold(t *testing.T, db *sqlite.DB, id, title, bp string, hold model.Hold) {
	t.Helper()
	r := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: "P1", SpecVersion: 1,
		Spec: model.Spec{Title: title}, Branch: "b", Hold: hold, Status: model.StatusSubmitted, Size: "m", Flow: model.FlowBlueprint}
	if err := state.InsertRequirement(context.Background(), db, r); err != nil {
		t.Fatal(err)
	}
	exec(t, db, `UPDATE requirements SET bp = ? WHERE id = ?`, bp, id)
}

func endRun(t *testing.T, db *sqlite.DB, id, outcome, note string, ended time.Time) {
	t.Helper()
	exec(t, db, `UPDATE runs SET status = 'ended', outcome = ?, note = ?, ended_at = ?, pid = NULL WHERE id = ?`, outcome, note, at(ended), id)
}

// pipelineWorld is a blueprint-flow database with every status the Pipeline
// page tells apart. A blueprint requirement has no steps rows (D-253).
func pipelineWorld(t *testing.T) *sqlite.DB {
	db := newWork(t)
	h := func(n time.Duration) time.Time { return pipeNow().Add(-n * time.Minute) }
	bpReq(t, db, "R-alpha-1", "Add the export command", `{"state":"coding"}`)
	addRun(t, db, "r1aa", "R-alpha-1", "coder", "running", h(30), `{"cost_usd":0.5,"input_tokens":120000,"output_tokens":8000}`)
	bpReq(t, db, "R-alpha-2", "Check run is live", `{"state":"checking"}`)
	addRun(t, db, "r2bb", "R-alpha-2", "check", "running", h(5), nil)
	bpReq(t, db, "R-alpha-3", "Paused for quota", `{"state":"waiting","reason":"quota","wait_cause":"模型额度用尽，暂停派发"}`)
	bpReq(t, db, "R-alpha-4", "Handed off after bad result", `{"state":"handed_off","handoff_class":"owner","fault":"coder_died"}`)
	addRun(t, db, "r4dd", "R-alpha-4", "coder", "running", h(120), nil)
	endRun(t, db, "r4dd", "bad_result", "tests still red after 3 repair rounds", h(100))
	bpReqHold(t, db, "R-beta-1", "Wait for CI", `{"state":"ci_wait","branch":"task/beta-1"}`, model.HoldOwner)
	exec(t, db, `INSERT INTO pull_requests (req_id, number, head_branch, head_sha, state) VALUES ('R-beta-1', 42, 'task/beta-1', 'abc', 'open')`)
	exec(t, db, `INSERT INTO asks (id, req_id, h_item, subject, what, changes, checked, options, recommended, status, sent_at, deadline, category)
		VALUES ('Q-beta-1', 'R-beta-1', 'H1', 'R-beta-1', 'Pick the schema?', 'c', 'k', '["a","b"]', 'a', 'open', ?, ?, 'A')`, at(h(60)), at(pipeNow().Add(48*time.Hour)))
	bpReq(t, db, "R-beta-2", "Blocked by a prerequisite", `{"state":"waiting","reason":"deps"}`)
	if err := state.NewEngine(clock.NewFake(pipeNow()), state.Config{}).SetAfter(context.Background(), db, "R-beta-2", model.AfterOf([]string{"R-alpha-1"})); err != nil {
		t.Fatal(err)
	}
	bpReq(t, db, "R-alpha-5", "Merged long ago", `{"state":"done","merged":1}`)
	exec(t, db, `INSERT INTO pull_requests (req_id, number, head_branch, head_sha, state) VALUES ('R-alpha-5', 7, 'task/alpha-5', 'def', 'merged')`)
	addRun(t, db, "r5ee", "R-alpha-5", "merge", "running", h(600), nil)
	endRun(t, db, "r5ee", "ok", "merged", h(590))
	bpReq(t, db, "R-alpha-6", "Dropped by owner", `{"state":"dropped","dropped_reason":"superseded"}`)
	exec(t, db, `UPDATE requirements SET dropped_reason = 'superseded' WHERE id = 'R-alpha-6'`)
	addRun(t, db, "r6ff", "R-alpha-6", "coder", "running", h(900), nil)
	endRun(t, db, "r6ff", "ok", "", h(880))
	return db
}

func pipelineSource(db *sqlite.DB, t *testing.T) Source {
	return Source{Work: db, Clock: clock.NewFake(pipeNow()), Home: t.TempDir(), Loc: time.UTC,
		Alive: func(int, string) bool { return true },
		Repo:  func(p string) string { return "acme/" + p }}
}

func getJSON(t *testing.T, h http.Handler, path string, out any) int {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code == http.StatusOK && out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("%s: %v\n%s", path, err, rec.Body.String())
		}
	}
	return rec.Code
}

// golden writes raw daemon answers to web/fixtures when FOREMAN_UPDATE_GOLDEN is
// set and otherwise checks they have not drifted (the web tests read them).
func golden(t *testing.T, name string, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var norm any // sorted keys, the form internal/web's golden helper compares
	if err := json.Unmarshal(raw, &norm); err != nil {
		t.Fatal(err)
	}
	got, err := json.MarshalIndent(norm, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("..", "..", "..", "web", "fixtures", name)
	if os.Getenv("FOREMAN_UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s: %v (run with FOREMAN_UPDATE_GOLDEN=1)", name, err)
	}
	if string(want) != string(got) {
		t.Errorf("%s drifted from the daemon's answer; rerun with FOREMAN_UPDATE_GOLDEN=1", name)
	}
}

// test:status-exposes-pipeline-facts (D-497): status carries what the Pipeline
// page needs for a blueprint requirement: why it waits, its hold, who a
// hand-off is for, when its latest problem happened and its PR with a link.
func TestStatusExposesPipelineFacts(t *testing.T) {
	src := pipelineSource(pipelineWorld(t), t)
	var st Status
	if code := getJSON(t, src.Handler(), StatusPath, &st); code != 200 {
		t.Fatalf("status = %d", code)
	}
	got := map[string]Req{}
	for _, r := range st.Requirements {
		got[r.ID] = r
	}
	if _, ok := got["R-alpha-5"]; ok {
		t.Errorf("a done requirement is listed as active")
	}
	if r := got["R-alpha-3"]; r.BPReason != "quota" {
		t.Errorf("R-alpha-3 bp_reason = %q, want quota", r.BPReason)
	}
	if r := got["R-alpha-4"]; r.HandoffClass != "owner" || r.Fault != "coder_died" || !r.NoteAt.Equal(pipeNow().Add(-100*time.Minute)) {
		t.Errorf("R-alpha-4 = %+v, want handoff_class owner, fault coder_died, note_at 100 min ago", r)
	}
	pr := got["R-beta-1"].PR
	if pr == nil || pr.Number != 42 || pr.State != "open" || pr.URL != "https://github.com/acme/beta/pull/42" {
		t.Errorf("R-beta-1 pr = %+v, want #42 open with its github.com URL", pr)
	}
	if got["R-alpha-1"].PR != nil {
		t.Errorf("a requirement without a PR carries one: %+v", got["R-alpha-1"].PR)
	}
	live := map[string]string{}
	for _, s := range st.Sessions {
		live[s.ReqID] = s.Role
	}
	if live["R-alpha-2"] != "check" || live["R-alpha-1"] != "coder" {
		t.Errorf("sessions = %v, want live check run for R-alpha-2 and coder for R-alpha-1", live)
	}
	golden(t, "status.pipeline.golden.json", st)
}

// test:pipeline-recent-lists-finished (D-497): the recently finished list holds
// done and dropped requirements, newest first, with the dropped reason and PR.
func TestPipelineRecentListsFinished(t *testing.T) {
	src := pipelineSource(pipelineWorld(t), t)
	var rec struct {
		Requirements []Req `json:"requirements"`
	}
	if code := getJSON(t, src.Handler(), RecentPath, &rec); code != 200 {
		t.Fatalf("recent = %d", code)
	}
	var ids []string
	for _, r := range rec.Requirements {
		ids = append(ids, r.ID)
	}
	if strings.Join(ids, ",") != "R-alpha-5,R-alpha-6" {
		t.Fatalf("recent = %v, want R-alpha-5 then R-alpha-6 (newest first, no active ones)", ids)
	}
	if r := rec.Requirements[0]; r.Phase != "done" || r.PR == nil || r.PR.State != "merged" || r.PR.URL != "https://github.com/acme/alpha/pull/7" {
		t.Errorf("done row = %+v", r)
	}
	if r := rec.Requirements[1]; r.Phase != "dropped" || r.DroppedReason != "superseded" {
		t.Errorf("dropped row = %+v", r)
	}
	if !rec.Requirements[0].LastEnded.Equal(pipeNow().Add(-590 * time.Minute)) {
		t.Errorf("last_ended = %v", rec.Requirements[0].LastEnded)
	}
	golden(t, "recent.golden.json", rec)
}

// test:pipeline-requirement-detail (D-497): the detail answer is the requirement
// with its runs timeline (oldest first, notes bounded) and its asks; an unknown
// id is 404.
func TestPipelineRequirementDetail(t *testing.T) {
	db := pipelineWorld(t)
	exec(t, db, `UPDATE runs SET note = ? WHERE id = 'r4dd'`, strings.Repeat("x", 5000))
	src := pipelineSource(db, t)
	var d RequirementDetail
	if code := getJSON(t, src.Handler(), RequirementPath+"?id=R-alpha-4", &d); code != 200 {
		t.Fatalf("detail = %d", code)
	}
	if d.Req.ID != "R-alpha-4" || d.Req.HandoffClass != "owner" {
		t.Errorf("req = %+v", d.Req)
	}
	if len(d.Runs) != 1 || d.Runs[0].ID != "r4dd" || d.Runs[0].Role != "coder" || d.Runs[0].Outcome != "bad_result" ||
		!d.Runs[0].EndedAt.Equal(pipeNow().Add(-100*time.Minute)) {
		t.Fatalf("runs = %+v", d.Runs)
	}
	if n := len([]rune(d.Runs[0].Note)); n == 0 || n > 700 {
		t.Errorf("note length = %d, want bounded to about 600", n)
	}
	var b RequirementDetail
	getJSON(t, src.Handler(), RequirementPath+"?id=R-beta-1", &b)
	if len(b.Asks) != 1 || b.Asks[0].ID != "Q-beta-1" || b.Asks[0].Status != "open" || b.Asks[0].What != "Pick the schema?" {
		t.Errorf("asks = %+v", b.Asks)
	}
	var done RequirementDetail
	if code := getJSON(t, src.Handler(), RequirementPath+"?id=R-alpha-5", &done); code != 200 || done.Req.Phase != "done" || done.Req.PR == nil {
		t.Errorf("a finished requirement has a detail too: %d %+v", code, done.Req)
	}
	if code := getJSON(t, src.Handler(), RequirementPath+"?id=R-nope-9", nil); code != 404 {
		t.Errorf("unknown id = %d, want 404", code)
	}
	if code := getJSON(t, src.Handler(), RequirementPath, nil); code != 400 {
		t.Errorf("missing id = %d, want 400", code)
	}
	golden(t, "requirement.golden.json", b)
}
