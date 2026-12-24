package lifecycle

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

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
