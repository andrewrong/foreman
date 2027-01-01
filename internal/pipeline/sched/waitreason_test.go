package sched

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:wait-cause-follows-the-current-cause (D-729): a requirement waiting to
// start records why, as of this Tick: a closed health gate, no free session
// slot, a usage limit (only then "model quota"), an unserved project; nothing
// once it no longer waits.
func TestWaitCauseFollowsTheCurrentCause(t *testing.T) {
	ctx := context.Background()
	open, unserved := true, ""
	p := newTestProject().project("p")
	p.CodeOpen = func() bool { return open }
	p.Served = func() bool { return unserved == "" }
	p.Unserved = func() string { return unserved }
	s, _ := multiEnv(t, p) // one session worker
	var paused time.Time
	s.d.QuotaPausedUntil = func() time.Time { return paused }
	for _, id := range []string{"R-p-1", "R-p-2", "R-gone-1"} {
		req := model.Requirement{ID: id, Kind: "feature", Source: "owner", Priority: "P2", Flow: model.FlowBlueprint, SpecVersion: 1, Branch: "foreman/" + id, Size: "s", Status: "submitted"}
		if err := state.InsertRequirement(ctx, s.d.DB, req); err != nil {
			t.Fatal(err)
		}
		execSQL(t, s, `UPDATE requirements SET bp = '{"state":"waiting","reason":"quota","resume_stage":"queued"}' WHERE id = '`+id+`'`)
	}
	cause := func(id string) string {
		t.Helper()
		if _, err := s.blueprint(ctx); err != nil {
			t.Fatal(err)
		}
		var v string
		if err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRow(`SELECT COALESCE(json_extract(bp, '$.wait_cause'), '') FROM requirements WHERE id = ?`, id).Scan(&v)
		}); err != nil {
			t.Fatal(err)
		}
		return v
	}
	ask := func(id string) bool {
		t.Helper()
		ok, err := s.BlueprintHost().Acquire(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	want := func(step, got, sub string) {
		t.Helper()
		if !strings.Contains(got, sub) || (sub != "模型额度" && strings.Contains(got, "模型额度")) {
			t.Errorf("%s: cause = %q, want %q", step, got, sub)
		}
	}

	open = false
	ask("R-p-2")
	want("health gate", cause("R-p-2"), "主干健康闸门关闭")
	open = true
	if !ask("R-p-1") || ask("R-p-2") {
		t.Fatal("precondition: one slot, taken by R-p-1")
	}
	want("slot", cause("R-p-2"), "没有空闲的开发会话槽位")
	paused = s.d.Clock.Now().Add(time.Hour)
	want("usage limit", cause("R-p-2"), "模型额度")
	paused = time.Time{}
	unserved = "OB-8 隐私基线未通过"
	want("unserved", cause("R-p-2"), "项目未被服务：OB-8 隐私基线未通过")
	want("project gone", cause("R-gone-1"), "项目未被服务")
	unserved = ""
	execSQL(t, s, `UPDATE requirements SET bp = json_set(bp, '$.state', 'coding') WHERE id = 'R-p-2'`)
	if got := cause("R-p-2"); got != "" {
		t.Errorf("no longer waiting, cause = %q", got)
	}
}
