package lifecycle

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// retitled is a bundle draft whose parts carry the given titles.
func retitled(reqID string, titles ...string) map[string]any {
	d := bundleInboxDraft(reqID)
	base := d["parts"].([]any)[0].(map[string]any)
	var parts []any
	for _, t := range titles {
		p := map[string]any{}
		for k, v := range base {
			p[k] = v
		}
		sp := map[string]any{}
		for k, v := range base["spec"].(map[string]any) {
			sp[k] = v
		}
		sp["title"] = t
		p["spec"] = sp
		parts = append(parts, p)
	}
	d["parts"] = parts
	return d
}

// handBack submits a three-part bundle and puts it in the state a part
// blocked on a spec conflict leaves it in: handed off to the requirement
// window while part 2 (index 1) was being built (D-593 5, D-454).
func handBack(t *testing.T, e *inboxEnv, reqID string) {
	t.Helper()
	putInbox(t, e.home, "bundle.json", retitled(reqID, "part one", "part two", "part three"))
	if _, err := e.s.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	bp := `{"state":"handed_off","plan":"done","handoff_from":"coding","handoff_class":"requirement","parts_total":3,"part_idx":1,"turn_ceiling":100,"cost_cap":5,"branch":"foreman/R-p-1"}`
	if err := e.s.d.DB.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE requirements SET bp = ? WHERE id = ?`, bp, reqID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// The window revises the blocked part and the ones after it and resubmits
// under the same req_id: the inbox replaces Parts[PartIdx..] of the one
// requirement, keeps the finished parts, makes the new part the spec the coder
// reads, and sends the requirement on (D-593 5).
func TestInboxResubmitReplacesRemainingParts(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	handBack(t, e, "R-p-1")
	putInbox(t, e.home, "again.json", retitled("R-p-1", "part two, revised", "part three, split", "part four"))
	if handled, err := e.s.Inbox(context.Background()); err != nil || !handled {
		t.Fatalf("inbox = %v, %v", handled, err)
	}
	var raw, bp string
	e.row(`SELECT spec, bp FROM requirements WHERE id = 'R-p-1'`, &raw, &bp)
	var sp model.Spec
	if err := json.Unmarshal([]byte(raw), &sp); err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, p := range sp.Parts {
		titles = append(titles, p.Title)
	}
	if got := strings.Join(titles, "|"); got != "part one|part two, revised|part three, split|part four" {
		t.Errorf("parts after resubmit = %s", got)
	}
	if sp.Title != "part two, revised" {
		t.Errorf("the spec the coder reads is %q, want the revised part being built", sp.Title)
	}
	var m struct {
		State string `json:"state"`
		Total int    `json:"parts_total"`
		Idx   int    `json:"part_idx"`
	}
	if err := json.Unmarshal([]byte(bp), &m); err != nil {
		t.Fatal(err)
	}
	if m.State != "queued" || m.Total != 4 || m.Idx != 1 {
		t.Errorf("machine after resubmit = %+v, want queued, 4 parts, still at part index 1", m)
	}
	if n := e.count(`SELECT COUNT(*) FROM requirements`); n != 1 {
		t.Errorf("a resubmit is the same requirement, got %d rows", n)
	}
}

// A bundle id can be reused only while the bundle is handed back: in any other
// state, for a plain draft, for an ordinary requirement's id, or when the
// resubmitted parts would exceed MaxBundleParts, the draft is rejected and the
// stored bundle is untouched.
func TestInboxResubmitRefused(t *testing.T) {
	t.Parallel()
	over := make([]string, 20) // the finished part one plus 20 resubmitted
	for i := range over {
		over[i] = "p"
	}
	cases := []struct {
		name  string
		setup string // sql run before the resubmit
		draft func() map[string]any
		want  string
	}{
		{"not handed back", `UPDATE requirements SET bp = '{"state":"coding","parts_total":3,"part_idx":1}'`,
			func() map[string]any { return retitled("R-p-1", "x") }, "already used"},
		{"plain draft for a bundle", "",
			func() map[string]any { return inboxDraft("R-p-1", "m") }, "already used"},
		{"too many parts", "",
			func() map[string]any { return retitled("R-p-1", over...) }, "MaxBundleParts"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newInboxEnv(t)
			handBack(t, e, "R-p-1")
			if c.setup != "" {
				if err := e.s.d.DB.Write(context.Background(), func(tx *sql.Tx) error { _, err := tx.Exec(c.setup); return err }); err != nil {
					t.Fatal(err)
				}
			}
			putInbox(t, e.home, "again.json", c.draft())
			if _, err := e.s.Inbox(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := e.rejectedReason("again.json"); !strings.Contains(got, c.want) {
				t.Errorf("rejection = %q, want it to say %q", got, c.want)
			}
			var raw string
			e.row(`SELECT spec FROM requirements WHERE id = 'R-p-1'`, &raw)
			if !strings.Contains(raw, "part three") || strings.Contains(raw, `"title":"x"`) {
				t.Errorf("stored bundle changed: %s", raw)
			}
		})
	}
}

func (e *inboxEnv) exec(q string, args ...any) {
	e.t.Helper()
	if err := e.s.d.DB.Write(context.Background(), func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err }); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
}

// reviewRanOut submits a three-part bundle, puts part 2 under review with both
// repair rounds used, and lets ev hand it off through the real machine.
func reviewRanOut(t *testing.T, e *inboxEnv, reqID, bp string, ev blueprint.Event) {
	t.Helper()
	putInbox(t, e.home, "bundle.json", retitled(reqID, "part one", "part two", "part three"))
	if _, err := e.s.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE requirements SET bp = ?, guidance = 'old hint', guidance_at = '2026-01-01T00:00:00Z' WHERE id = ?`, bp, reqID)
	if _, err := e.s.Blueprint().Apply(context.Background(), reqID, ev); err != nil {
		t.Fatal(err)
	}
}

const reviewingAtCap = `{"state":"reviewing","plan":"done","parts_total":3,"part_idx":1,"repair_rounds":2,"signatures":["a","b"],"session_ids":["s1","s2"],"turn_ceiling":100,"cost_cap":5,"branch":"foreman/R-p-1"}`

func thirdRejection() blueprint.Event {
	return blueprint.Event{Name: "review_changes", Signature: "c", Findings: []blueprint.Finding{{Severity: "blocking", Path: "a.go", Line: 1, Problem: "old acceptance not met", CloseWhen: "it is"}}}
}

// A bundle handed off because the part's review used up its repair rounds is
// resubmitted like one handed back on the requirement: the corrected part
// starts over with fresh rounds, nothing said about the old text survives, and
// the open question to the owner is closed for good (D-713).
func TestInboxResubmitAfterReviewRoundsRanOut(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	reviewRanOut(t, e, "R-p-1", reviewingAtCap, thirdRejection())
	var askID string
	e.row(`SELECT id FROM asks WHERE req_id = 'R-p-1' AND status = 'open'`, &askID)
	putInbox(t, e.home, "again.json", retitled("R-p-1", "part two, revised", "part three"))
	if _, err := e.s.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	var title, state, next string
	var rounds, idx int
	var sigs, guidance sql.NullString
	e.row(`SELECT json_extract(spec, '$.title'), json_extract(bp, '$.state'), json_extract(bp, '$.next_session'),
		json_extract(bp, '$.repair_rounds'), json_extract(bp, '$.part_idx'), json_extract(bp, '$.signatures'), guidance
		FROM requirements WHERE id = 'R-p-1'`, &title, &state, &next, &rounds, &idx, &sigs, &guidance)
	if title != "part two, revised" || state != "queued" || next != "part" || rounds != 0 || idx != 1 || sigs.Valid {
		t.Errorf("after resubmit: title %q state %s next %s rounds %d part %d signatures %v", title, state, next, rounds, idx, sigs)
	}
	if guidance.Valid {
		t.Errorf("guidance for the old text survives: %q", guidance.String)
	}
	if n := e.count(`SELECT COUNT(*) FROM findings WHERE req_id = 'R-p-1' AND status = 'open'`); n != 0 {
		t.Errorf("%d findings against the old text are still open", n)
	}
	if err := e.s.Blueprint().OwnerAnswer(context.Background(), "R-p-1", askID, "drop"); err == nil {
		t.Error("a late answer to the closed ask was accepted")
	}
	e.row(`SELECT json_extract(bp, '$.state') FROM requirements WHERE id = 'R-p-1'`, &state)
	if state != "queued" {
		t.Errorf("a late answer moved the requirement to %s", state)
	}
}

// Every other hand-off keeps refusing the id, and the rejection says in which
// state the requirement is and what the window can do instead (D-713).
func TestInboxResubmitRefusedHandoffs(t *testing.T) {
	t.Parallel()
	handed := func(class, from string, rounds int, ev string) string {
		return fmt.Sprintf(`UPDATE requirements SET bp = '{"state":"handed_off","handoff_class":%q,"handoff_from":%q,"repair_rounds":%d,"handoff_event":%q,"parts_total":3,"part_idx":1}'`, class, from, rounds, ev)
	}
	cases := []struct{ name, setup, want string }{
		{"foreman fault", handed("foreman", "reviewing", 2, "infra"), "handoff_class foreman"},
		{"ci", handed("owner", "ci_wait", 2, "ci_fail"), "from ci_wait"},
		{"coding", handed("owner", "coding", 2, "silent"), "from coding"},
		{"repeated finding", handed("owner", "reviewing", 1, "review_changes"), "from reviewing"},
		{"merge back conflict", handed("owner", "reviewing", 2, "merge_back_conflict"), "from reviewing"},
		{"still coding", `UPDATE requirements SET bp = '{"state":"coding","parts_total":3,"part_idx":1}'`, "state coding"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newInboxEnv(t)
			handBack(t, e, "R-p-1")
			e.exec(c.setup)
			putInbox(t, e.home, "again.json", retitled("R-p-1", "x"))
			if _, err := e.s.Inbox(context.Background()); err != nil {
				t.Fatal(err)
			}
			got := e.rejectedReason("again.json")
			for _, want := range []string{"already used", c.want, "new req_id"} {
				if !strings.Contains(got, want) {
					t.Errorf("rejection = %q, want it to say %q", got, want)
				}
			}
		})
	}
}

// A handed-off bundle that can take the remaining parts says so when a plain
// draft reuses its id.
func TestInboxResubmitRefusedPlainDraftSaysHow(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	handBack(t, e, "R-p-1")
	putInbox(t, e.home, "again.json", inboxDraft("R-p-1", "m"))
	if _, err := e.s.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := e.rejectedReason("again.json"); !strings.Contains(got, "parts") || !strings.Contains(got, "handed_off") {
		t.Errorf("rejection = %q, want it to ask for a bundle of the remaining parts", got)
	}
}
