package app

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/testkit"
)

func TestStallTickRoutesToTheWindow(t *testing.T) {
	r := newDigestRig(t, "")
	t.Setenv("PATH", "") // no claude: the window cannot be running
	win := filepath.Join(r.home, "windows", "demo-req")
	testkit.WriteFile(t, filepath.Join(win, "window.toml"), "kind = \"req\"\ncwd = \""+t.TempDir()+"\"\nproject = \"demo\"\n")
	r.req("R-demo-1")
	r.exec(`UPDATE requirements SET bp = '{"state":"handed_off","handoff_from":"ci_wait","signatures":["sigA"]}' WHERE id = 'R-demo-1'`)
	r.exec(`INSERT INTO asks (id, req_id, h_item, subject, what, changes, checked, options, recommended, status, sent_at, deadline)
		VALUES ('Q-demo-1', 'R-demo-1', 'H5', 'R-demo-1', '需求已转人工接手：CI 失败 TestPrice', 'c', '蓝图状态机 hold_ci', '[{"id":"retry"},{"id":"drop"}]', 'retry', 'open', ?, ?)`, ts(r.clk.Now()), ts(r.clk.Now()))
	cfg := Config{Home: r.home, Clock: r.clk}
	cfg.Notify.StallAfter, cfg.Notify.StallRemindAfter = schema.Duration(time.Hour), schema.Duration(12*time.Hour)
	r.clk.Advance(2 * time.Hour)
	r.app.TickStalls(r.ctx, cfg)
	r.app.TickStalls(r.ctx, cfg) // once per stall
	body, _ := os.ReadFile(filepath.Join(win, "mailbox", "000001.note"))
	var n, msg string
	if e := r.st.Work.Read(r.ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT count(*), COALESCE(max(message), '') FROM notify_queue WHERE kind = 'outcome_stall'`).Scan(&n, &msg)
	}); e != nil || !strings.Contains(string(body), "sigA") || !strings.Contains(string(body), "TestPrice") || n != "1" || !strings.Contains(msg, "foreman window demo-req") {
		t.Fatalf("mailbox note %q; owner notices %s: %q; error %v", body, n, msg, e)
	}
}
