package livetrack

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"
)

// test:req-verdict-judge (D-363)

func t0f() time.Time { return time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC) }

func items() []Item {
	return []Item{
		{ID: "A1", Verify: "test", Detail: "TestSum"},
		{ID: "A2", Verify: "ci", Detail: "go, web"},
		{ID: "A3", Verify: "reading"},
	}
}

func mergedFacts() Facts {
	return Facts{ID: "R-x-1", Title: "add Sum", Goal: "Sum adds", State: "done", Since: t0f(), PR: 7, Merged: true, MergedAt: t0f(), MergeSHA: "abcdef0123456789",
		Live: true, LiveAt: t0f().Add(time.Hour), LiveCommit: "abcdef0123456789", Items: items(),
		CheckNote: "acceptance executed: A1 pass (exit 0)", ReviewOK: true}
}

// TestReqVerdictJudge: the verdict is one of five, from the recorded facts alone.
func TestReqVerdictJudge(t *testing.T) {
	t.Parallel()
	d := mergedFacts()
	noProof := mergedFacts()
	noProof.CheckNote = ""
	notLive := mergedFacts()
	notLive.Live, notLive.LiveAt, notLive.LiveCommit = false, time.Time{}, ""
	notLive.State = "done"
	coding := Facts{ID: "R-x-2", State: "coding", Since: t0f(), Items: items()}
	handed := Facts{ID: "R-x-3", State: "handed_off", Since: t0f(), Reason: "L0 failed twice", Items: items()}
	hold := Facts{ID: "R-x-4", State: "hold_cost", Since: t0f(), Items: items()}
	dropped := Facts{ID: "R-x-5", State: "dropped", Since: t0f(), Reason: "owner dropped it", Items: items()}
	ci := Facts{ID: "R-x-6", State: "ci_wait", Since: t0f(), Items: items()}

	cases := []struct {
		name     string
		f        Facts
		kind     string
		unproven []string
		wait     string // a substring of the next-step text
	}{
		{"done: merged, live, every item proven", d, KindDone, nil, ""},
		{"merged, an item without proof", noProof, KindMergedUnproven, []string{"A1"}, ""},
		{"merged and proven but not yet live", notLive, KindInProgress, nil, "线上"},
		{"coding", coding, KindInProgress, nil, "开发"},
		{"waiting for CI", ci, KindInProgress, nil, "CI"},
		{"handed off", handed, KindNeedsOwner, nil, "foreman continue R-x-3"},
		{"cost hold", hold, KindNeedsOwner, nil, "成本"},
		{"dropped", dropped, KindFailedOrDropped, nil, "owner dropped it"},
	}
	for _, c := range cases {
		v := Judge(c.f)
		if v.Kind != c.kind {
			t.Errorf("%s: kind %s, want %s", c.name, v.Kind, c.kind)
		}
		if !slices.Equal(v.Unproven, c.unproven) {
			t.Errorf("%s: unproven %v, want %v", c.name, v.Unproven, c.unproven)
		}
		if !strings.Contains(v.Next, c.wait) {
			t.Errorf("%s: next %q lacks %q", c.name, v.Next, c.wait)
		}
	}
	v := Judge(d)
	want := map[string]string{"A1": "测试 TestSum", "A2": "CI go success", "A3": "审查通过"}
	for _, p := range v.Proofs {
		if !p.OK || !strings.Contains(p.Text, want[p.ID]) {
			t.Errorf("proof %s: %+v, want text with %q", p.ID, p, want[p.ID])
		}
	}
	if len(v.Proofs) != 3 || !strings.Contains(v.Proofs[1].Text, "web success") {
		t.Errorf("proofs %+v: want 3, the CI item naming both jobs", v.Proofs)
	}
	if got := Judge(coding); got.Kind != KindInProgress || !got.Since.Equal(t0f()) || got.State != "coding" {
		t.Errorf("in progress keeps its state and since: %+v", got)
	}
	// A merged requirement whose item has no proof is never done, however live it is.
	if Judge(noProof).Kind == KindDone {
		t.Error("an unproven merged requirement is done")
	}
}

// test:req-verdict-load (D-363)
// TestReqVerdictLoad reads the facts from work.db: the spec's items, the note of
// the latest passed check run, the reviewer's approval, the pull request and the
// live row.
func TestReqVerdictLoad(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.merged("R-x-1", "add Sum", "abcdef0123456789")
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		err := r.st.Work.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err })
		if err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE requirements SET spec = json_object('title', 'add Sum', 'goal', 'Sum adds two ints',
		'outcome', json_array(json_object('id', 'A1', 'verify', 'test', 'verify_detail', 'TestSum'),
		json_object('id', 'A2', 'verify', 'ci', 'verify_detail', 'go'))),
		bp = json_object('state', 'done', 'entered_at', '2026-12-06T09:00:00Z') WHERE id = 'R-x-1'`)
	exec(`INSERT INTO pull_requests (req_id, number, head_branch, state) VALUES ('R-x-1', 7, 'foreman/x', 'merged')`)
	exec(`UPDATE req_live SET state = 'live', how = 'deploy', live_at = '2026-12-06T09:30:00Z', live_commit = 'abcdef0123456789'`)
	run := func(id, role, outcome, note, at string) {
		exec(`INSERT INTO runs (id, req_id, role, status, spec_version, dir, config_rev, started_at, ended_at, outcome, note)
			VALUES (?, 'R-x-1', ?, 'ended', 1, 'd', 1, ?, ?, ?, ?)`, id, role, at, at, outcome, note)
	}
	run("r1", "check", "ok", "acceptance executed: A1 pass (exit 0)", "2026-12-06T08:10:00Z")

	v, err := Load(ctx, r.st.Work, "R-x-1")
	if err != nil {
		t.Fatal(err)
	}
	if v.Kind != KindDone || v.PR != 7 || v.Title != "add Sum" || v.Goal != "Sum adds two ints" || v.MergeSHA != "abcdef0123456789" {
		t.Errorf("verdict %+v, want done, PR 7, title and goal from the spec", v)
	}
	if !v.Submitted.Equal(time.Date(2026, 12, 6, 8, 10, 0, 0, time.UTC)) || !v.LiveAt.Equal(time.Date(2026, 12, 6, 9, 30, 0, 0, time.UTC)) {
		t.Errorf("submitted %v live at %v", v.Submitted, v.LiveAt)
	}
	// The same requirement whose check note never named A1 is merged_unproven.
	exec(`UPDATE runs SET note = 'acceptance executed: ' WHERE id = 'r1'`)
	v, err = Load(ctx, r.st.Work, "R-x-1")
	if err != nil {
		t.Fatal(err)
	}
	if v.Kind != KindMergedUnproven || !slices.Equal(v.Unproven, []string{"A1"}) {
		t.Errorf("verdict %s unproven %v, want merged_unproven [A1]", v.Kind, v.Unproven)
	}
}
