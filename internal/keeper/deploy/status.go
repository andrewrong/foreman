package deploy

import (
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// StatusText is the keeper section of `foreman status` (owner-facing): each
// service's current version, whether it runs, and its latest deployment.
func StatusText(m map[string]*services.Service) string {
	if len(m) == 0 {
		return ""
	}
	all := sorted(m)
	var b strings.Builder
	b.WriteString("\nkeeper 服务\n")
	for _, s := range all {
		cur := short(CurrentSHA(s))
		if cur == "" {
			cur = "未部署"
		}
		state := "已停止"
		switch pf, ok, _ := supervise.ReadPid(s.Dir); {
		case Spec(s).OwnerStopped():
			state = "owner 已停止"
		case ok && pf.Alive():
			state = "运行中"
		}
		fmt.Fprintf(&b, "  %-18s 版本 %-9s %s", s.Name, cur, state)
		if recs := Records(s); len(recs) > 0 {
			r := recs[len(recs)-1]
			fmt.Fprintf(&b, "；最近部署 %s %s→%s %s", r.Time.Local().Format("01-02 15:04"), short(r.From), short(r.To), r.Result)
		}
		b.WriteString("\n")
	}
	return b.String()
}
