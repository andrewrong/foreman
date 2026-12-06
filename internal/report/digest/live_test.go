package digest

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/report/livetrack"
)

// TestDigestLiveSections: with live tracking the digest lists what went live
// yesterday (by live_at, not by merge) and, apart, what is merged but not live
// yet; a tracking-only project keeps "昨天合并" (D-331 5).
func TestDigestLiveSections(t *testing.T) {
	r := newRig(t, "")
	r.d.Live = &livetrack.Tracker{DB: r.st.Work, Clock: r.clk}
	r.d.Tracking = map[string]bool{"fore": true}
	r.d.Projects = []string{"demo", "fore"}
	row := func(id, title, mergedAt, state, liveAt string) {
		t.Helper()
		err := r.st.Work.Write(context.Background(), func(tx *sql.Tx) error {
			if _, err := tx.Exec(`INSERT INTO requirements (id, kind, source, priority, spec_version, spec, branch, size)
				VALUES (?, 'feature', 'owner', 'P2', 1, json_object('title', ?), 'foreman/x', 's')`, id, title); err != nil {
				return err
			}
			_, err := tx.Exec(`INSERT INTO req_live (req_id, project, merged_at, merge_sha, files, state, how, live_at)
				VALUES (?, 'demo', ?, 's', '["src/a.go"]', ?, CASE WHEN ? = 'live' THEN 'deploy' ELSE '' END, NULLIF(?, ''))`,
				id, mergedAt, state, state, liveAt)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// The zone is UTC+8: yesterday is 12-01 local, 11-30T16:00Z to 12-01T16:00Z.
	row("R-demo-1", "live yesterday after an old merge", "2026-11-28T03:00:00.000000000Z", "live", "2026-12-01T03:00:00.000000000Z")
	row("R-demo-2", "merged yesterday, not live", "2026-12-01T04:00:00.000000000Z", "pending", "")
	row("R-demo-3", "went live today", "2026-12-01T05:00:00.000000000Z", "live", "2026-12-02T00:30:00.000000000Z")
	text, err := r.d.Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	demo, _, _ := strings.Cut(strings.SplitN(text, "【demo】", 2)[1], "【fore】")
	for _, want := range []string{"昨天上线（1）", "R-demo-1 live yesterday after an old merge", "已合并未上线（1）", "R-demo-2 merged yesterday, not live"} {
		if !strings.Contains(demo, want) {
			t.Errorf("demo lacks %q:\n%s", want, demo)
		}
	}
	if strings.Contains(demo, "昨天合并") || strings.Contains(strings.SplitN(demo, "已合并未上线", 2)[0], "R-demo-3") {
		t.Errorf("a live project says 昨天合并 or lists today's live under yesterday:\n%s", demo)
	}
	if fore := strings.SplitN(text, "【fore】", 2)[1]; strings.Contains(fore, "昨天上线") || strings.Contains(fore, "已合并未上线") {
		t.Errorf("a tracking-only project has live sections:\n%s", fore)
	}
}
