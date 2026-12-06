package client

import (
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
)

// test:status-shows-recent-rejections (D-290): the rejected drafts of the last
// 24 hours are listed in Chinese, and the section is absent when there are none.
func TestStatusShowsRecentRejections(t *testing.T) {
	st := fixture()
	if strings.Contains(Render(st, time.UTC), "被拒绝") {
		t.Error("the rejection section is shown without a rejection")
	}
	st.Rejections = []server.Rejection{{At: tnow().Add(-90 * time.Minute), Subject: "bad.json", Message: "草稿 bad.json 被拒绝：缺少验收标准"}}
	got := Render(st, time.UTC)
	for _, want := range []string{"近 24 小时被拒绝的需求草稿（1）", "bad.json", "缺少验收标准", "1h30m"} {
		if !strings.Contains(got, want) {
			t.Errorf("render lacks %q:\n%s", want, got)
		}
	}
}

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
