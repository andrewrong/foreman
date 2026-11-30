package client

import (
	"fmt"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
)

// resourceSection renders the shared-resource levels, the GitHub calls of the
// last hour and the alerts that hold (D-120 2, 3). Nothing is written when the
// daemon did not serve them.
func resourceSection(b *strings.Builder, st server.Status, loc *time.Location) {
	r := st.Resources
	if r == nil {
		return
	}
	if len(r.Alerts) > 0 {
		b.WriteString("\n资源告警\n")
		for _, a := range r.Alerts {
			fmt.Fprintf(b, "  %s\n", a)
		}
	}
	b.WriteString("\n公共资源\n")
	for _, l := range r.GitHub {
		fmt.Fprintf(b, "  %-16s 剩余 %d/%d%s\n", l.Resource, l.Remaining, l.Limit, resetText(l, loc))
	}
	for _, l := range r.Models {
		fmt.Fprintf(b, "  %-24s 剩余 %d%%%s\n", l.Resource, l.Remaining, resetText(l, loc))
	}
	if len(r.GitHub) == 0 && len(r.Models) == 0 {
		b.WriteString("  暂无读数\n")
	}
	fmt.Fprintf(b, "  最近一小时 GitHub 调用：REST %d 次，GraphQL %d 点\n", r.RESTLastHour, r.GraphQLLastHour)
}

func resetText(l server.ResLine, loc *time.Location) string {
	if l.ResetsAt.IsZero() {
		return ""
	}
	return "，重置于 " + l.ResetsAt.In(loc).Format("01-02 15:04")
}
