package livetrack

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

func lastLine(s string) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return l[len(l)-1]
}

// Every owner line ends with "你要做的：…": a live notice needs nothing, but one
// with unproven acceptance items says where to look (D-381).
func TestOwnerNoticeLiveSaysWhatToDo(t *testing.T) {
	r := newRig(t)
	r.merged("R-demo-1", "加缓存", "aaa", "internal/x/x.go")
	r.merged("R-demo-3", "改日志", "ccc", "internal/z/z.go")
	r.proven("R-demo-1", "A1", "缓存热点查询", 5)
	r.checkRun("R-demo-1", "acceptance executed: A1 pass (exit 0)")
	r.proven("R-demo-3", "A1", "日志不再重复", 6)
	if _, err := r.tr.MarkLive(context.Background(), "demo", "d1d1d1d9999", []string{"aaa", "ccc"}); err != nil {
		t.Fatal(err)
	}
	got := r.queued()
	if len(got) != 2 {
		t.Fatalf("queued %q", got)
	}
	if l := lastLine(got[0]); !strings.HasPrefix(l, "你要做的：无需操作") {
		t.Errorf("proven live line: %q", l)
	}
	if l := lastLine(got[1]); !strings.HasPrefix(l, "你要做的：") || !strings.Contains(l, "foreman status") {
		t.Errorf("unproven live line: %q", l)
	}
}

func TestOwnerNoticeIdleAndOpenListSayWhatToDo(t *testing.T) {
	r := newRunnerRig(t)
	r.run.IdleAfter = 3 * time.Hour
	r.run.OpenDaily = true
	seedReq(t, r.st.Work, "R-demo-1", "add the export button", model.HoldNone)
	r.exec(`UPDATE requirements SET bp = json_object('state', 'ci_wait', 'entered_at', '2026-12-06T09:00:00Z') WHERE id = 'R-demo-1'`)
	r.late = []Stuck{{ID: "R-demo-1", Title: "add the export button", Since: r.clk.Now(), Idle: "ci_wait"}}
	r.clk.Advance(4 * time.Hour)
	if err := r.tick(); err != nil {
		t.Fatal(err)
	}
	idle := r.idleRows(t)
	if len(idle) != 1 || !strings.HasPrefix(lastLine(idle[0].msg), "你要做的：") || !strings.Contains(lastLine(idle[0].msg), "foreman status") {
		t.Fatalf("idle notice: %v", idle)
	}
	open := r.openRows(t)
	if len(open) != 1 || !strings.HasPrefix(lastLine(open[0].msg), "你要做的：") {
		t.Fatalf("open list: %v", open)
	}
}
