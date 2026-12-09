package livetrack

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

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
	if len(r.queued()) != 0 {
		t.Fatalf("a notice before the requirement is live: %v", r.queued())
	}
	for i := 0; i < 2; i++ {
		if _, err := r.tr.MarkLive(ctx, "demo", "d1d1d1d9999", []string{"aaa"}); err != nil {
			t.Fatal(err)
		}
	}
	want := "R-demo-1|R-demo-1 已上线，线上版本 d1d1d1d"
	if got := r.queued(); len(got) != 1 || got[0] != want {
		t.Fatalf("queued %q, want [%q]", got, want)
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
	want := []string{"R-demo-1|R-demo-1 已上线：合并即完成，无需部署", "R-docsonly-2|R-docsonly-2 已上线：合并即完成，无需部署"}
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
