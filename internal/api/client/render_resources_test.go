package client

import (
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
)

// D-120 2, 3: status shows GitHub remaining/limit with the reset time, the
// model windows, the calls of the last hour and the alerts that hold.
func TestStatusRenderShowsGitHubRemaining(t *testing.T) {
	st := fixture()
	st.Resources = &server.Resources{
		GitHub: []server.ResLine{
			{Resource: "github/rest", Remaining: 4200, Limit: 5000, ResetsAt: tnow().Add(30 * time.Minute)},
			{Resource: "github/graphql", Remaining: 4990, Limit: 5000},
		},
		Models:          []server.ResLine{{Resource: "model/claude/max-1/7d", Remaining: 64, Limit: 100, ResetsAt: tnow().Add(48 * time.Hour)}},
		RESTLastHour:    312,
		GraphQLLastHour: 10,
		Alerts:          []string{"资源不足：github/rest 剩余 120/5000"},
	}
	out := Render(st, time.UTC)
	for _, want := range []string{
		"资源告警\n  资源不足：github/rest 剩余 120/5000\n",
		"公共资源\n",
		"github/rest      剩余 4200/5000，重置于 11-28 10:30\n",
		"github/graphql   剩余 4990/5000\n",
		"model/claude/max-1/7d    剩余 64%，重置于 11-30 10:00\n",
		"最近一小时 GitHub 调用：REST 312 次，GraphQL 10 点\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q in:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "cost (USD") {
		t.Errorf("cost section is gone:\n%s", out)
	}
	if strings.Contains(Render(fixture(), time.UTC), "公共资源") {
		t.Error("a status without Resources shows the resource section")
	}
}
