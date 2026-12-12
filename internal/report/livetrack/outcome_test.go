package livetrack

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

func (r *rig) exec(q string, args ...any) {
	r.t.Helper()
	err := r.st.Work.Write(context.Background(), func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err })
	if err != nil {
		r.t.Fatal(err)
	}
}

// proven gives requirement id one test item, its goal and a pull request.
func (r *rig) proven(id, item, goal string, pr int) {
	r.t.Helper()
	r.exec(`UPDATE requirements SET spec = json_object('title', json_extract(spec, '$.title'), 'goal', ?,
		'outcome', json_array(json_object('id', ?, 'verify', 'test', 'verify_detail', 'TestX'))) WHERE id = ?`, goal, item, id)
	r.exec(`INSERT INTO pull_requests (req_id, number, head_branch, state) VALUES (?, ?, 'foreman/x', 'merged')`, id, pr)
}

func (r *rig) checkRun(id, note string) {
	r.t.Helper()
	r.exec(`INSERT INTO runs (id, req_id, role, status, spec_version, dir, config_rev, started_at, ended_at, outcome, note)
		VALUES ('c-'||?, ?, 'check', 'ended', 1, 'd', 1, '2026-12-06T08:00:00Z', '2026-12-06T08:01:00Z', 'ok', ?)`, id, id, note)
}

// queued returns the outcome_live notices as "subject|message" lines.
func (r *rig) queued() []string {
	r.t.Helper()
	var out []string
	err := r.st.Work.Read(context.Background(), func(tx *sql.Tx) error {
		rs, err := tx.Query(`SELECT subject, message FROM notify_queue WHERE kind = 'outcome_live' ORDER BY id`)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var s, m string
			if err := rs.Scan(&s, &m); err != nil {
				return err
			}
			out = append(out, s+"|"+m)
		}
		return rs.Err()
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

// TestOwnerOutcomeLiveNotice: a requirement that a deploy made live leaves one
// owner notice naming the version, once even if the deploy is reported again
// (D-360).
func TestOwnerOutcomeLiveNotice(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.merged("R-demo-1", "加缓存", "aaa", "internal/x/x.go")
	r.merged("R-demo-3", "改日志", "ccc", "internal/z/z.go")
	r.proven("R-demo-1", "A1", "缓存热点查询", 5)
	r.checkRun("R-demo-1", "acceptance executed: A1 pass (exit 0)")
	r.proven("R-demo-3", "A1", "日志不再重复", 6) // no check run named A1: unproven
	if len(r.queued()) != 0 {
		t.Fatalf("a notice before the requirement is live: %v", r.queued())
	}
	for i := 0; i < 2; i++ {
		if _, err := r.tr.MarkLive(ctx, "demo", "d1d1d1d9999", []string{"aaa", "ccc"}); err != nil {
			t.Fatal(err)
		}
	}
	// The notice carries the requirement's context and its basis: proof counts and
	// version, or, for a merge with an unproven item, a different text (D-363).
	want := []string{
		"R-demo-1|R-demo-1 「加缓存」 已上线：验收 1/1 已证明，线上版本 d1d1d1d〔目标：缓存热点查询；PR #5〕\n你要做的：无需操作（已上线）",
		"R-demo-3|R-demo-3 「改日志」 已合并并上线，但 1 项验收未证明：A1；线上版本 d1d1d1d〔目标：日志不再重复；PR #6〕\n你要做的：无需操作（这只是提醒；要看未证明的验收项，执行 foreman status）",
	}
	if got := r.queued(); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("queued %q, want %q", got, want)
	}
}

// TestOwnerOutcomeLiveNoDeployNotice: a requirement that is complete at merge
// (no service, or only test and document paths) says so, once (D-360).
func TestOwnerOutcomeLiveNoDeployNotice(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.merged("R-demo-1", "只改文档", "aaa", "README.md")
	r.merged("R-docsonly-2", "无服务", "bbb", "x.go")
	for i := 0; i < 2; i++ {
		if err := r.tr.Classify(ctx); err != nil {
			t.Fatal(err)
		}
	}
	got := r.queued()
	want := []string{"R-demo-1|R-demo-1 「只改文档」 已上线（无验收项）：合并即完成，无需部署\n你要做的：无需操作（已上线）", "R-docsonly-2|R-docsonly-2 「无服务」 已上线（无验收项）：合并即完成，无需部署\n你要做的：无需操作（已上线）"}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("queued %q, want %q", got, want)
	}
}

// TestOwnerOutcomeLiveAfterAlarmIsOneMessage: a requirement the not-live alarm
// covered is told by the recovery notice alone; no second line is queued for it
// (D-360, D-331 4).
func TestOwnerOutcomeLiveAfterAlarmIsOneMessage(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.merged("R-demo-1", "加缓存", "aaa", "internal/x/x.go")
	r.merged("R-demo-2", "改配置", "bbb", "internal/y/y.go")
	r.clk.Advance(31 * time.Minute)
	got, _ := r.tr.Overdue(ctx, 30*time.Minute)
	if err := r.tr.MarkAlarmed(ctx, got[:1]); err != nil { // only demo-1 was alarmed
		t.Fatal(err)
	}
	if _, err := r.tr.MarkLive(ctx, "demo", "d1d1d1d", []string{"aaa", "bbb"}); err != nil {
		t.Fatal(err)
	}
	if q := r.queued(); len(q) != 1 || q[0][:8] != "R-demo-2" {
		t.Fatalf("queued %q, want only R-demo-2 (R-demo-1 is told by the recovery notice)", q)
	}
	if rec, _ := r.tr.Recovered(ctx); len(rec) != 1 || rec[0].ID != "R-demo-1" {
		t.Fatalf("recovered %v, want R-demo-1", rec)
	}
}
