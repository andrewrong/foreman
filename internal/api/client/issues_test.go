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
