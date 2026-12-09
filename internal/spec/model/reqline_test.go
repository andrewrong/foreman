package model

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// test:req-line-context (D-363): an owner notice names what the requirement is
// about: the id, the title and the goal cut so title and goal together fit 60
// characters, and the pull request number when there is one.
func TestReqLineContext(t *testing.T) {
	t.Parallel()
	got := ReqLine("R-optdesk-199", "修复定时任务重复触发", "定时任务在重启后会再触发一次", 42, "已转人工")
	want := "R-optdesk-199 「修复定时任务重复触发」已转人工〔目标：定时任务在重启后会再触发一次；PR #42〕"
	if got != want {
		t.Errorf("ReqLine =\n%s\nwant\n%s", got, want)
	}
	long := ReqLine("R-x-1", "标题", strings.Repeat("目", 100), 0, "已放弃")
	ctx := long[strings.Index(long, "〔"):]
	if n := utf8.RuneCountInString("标题") + utf8.RuneCountInString(strings.TrimSuffix(strings.TrimPrefix(ctx, "〔目标："), "〕")); n > 60 {
		t.Errorf("title+goal = %d runes, want <= 60: %s", n, long)
	}
	if !strings.Contains(long, "…〕") || strings.Contains(long, "PR #") {
		t.Errorf("a long goal ends in an ellipsis and no PR is named: %s", long)
	}
	if got := ReqLine("R-x-2", "", "", 0, " intake 已拒绝"); got != "R-x-2 intake 已拒绝" {
		t.Errorf("unknown title and goal add nothing: %q", got)
	}
	if got := ReqLine("R-x-3", "t", "第一行\n第二行", 7, "已上线"); !strings.Contains(got, "目标：第一行；") || strings.Contains(got, "\n") {
		t.Errorf("only the first goal line is used: %q", got)
	}
}
