package client

import (
	"strings"
	"testing"
	"time"
)

// D-105 1: open foreman issues are listed under their own Chinese heading; a
// daemon without any prints no such heading.
func TestStatusRenderShowsForemanIssues(t *testing.T) {
	st := fixture()
	if strings.Contains(Render(st, time.UTC), "foreman 自身问题") {
		t.Error("the issues heading is shown without an issue")
	}
	st.Issues = []string{"项目 optdesk 体检：沙箱或环境问题（operation not permitted），命令 go test ./..."}
	got := Render(st, time.UTC)
	if !strings.Contains(got, "\nforeman 自身问题\n  项目 optdesk 体检：沙箱或环境问题") {
		t.Errorf("render lacks the issue:\n%s", got)
	}
}

// test:status-shows-l0-waivers (D-224 3): status shows one Chinese line with the
// count of coder L0 waivers of the last 24 hours, and none when there are none.
func TestStatusShowsL0Waivers(t *testing.T) {
	st := fixture()
	if strings.Contains(Render(st, time.UTC), "豁免") {
		t.Error("the waiver line is shown without a waiver")
	}
	st.L0Waivers = 3
	if got := Render(st, time.UTC); !strings.Contains(got, "近 24 小时 coder 豁免 L0 检查 3 次") {
		t.Errorf("render lacks the waiver count:\n%s", got)
	}
}
