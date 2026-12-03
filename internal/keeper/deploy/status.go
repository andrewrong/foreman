package deploy

import (
	"context"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// StatusText is the keeper section of `foreman status` (owner-facing): each
// service's current version, whether it runs, whether what was merged is live
// ("已上线" or "已合并未上线"), what a waiting deploy waits for, and its latest
// deployment.
func StatusText(home string, m map[string]*services.Service) string {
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
			state = "已停止（owner）"
		case ok && pf.Alive():
			state = "运行中"
		}
		fmt.Fprintf(&b, "  %-18s 版本 %-9s %s", s.Name, cur, state)
		if t := LiveState(context.Background(), clock.Real(), home, s).Text(); t != "" {
			b.WriteString("；" + t)
		}
		if p, ok := readPending(s); ok && p.Manual != "" {
			fmt.Fprintf(&b, "；手动%s等待中：%s", p.Manual, p.Why)
		} else if ok {
			fmt.Fprintf(&b, "；部署等待中：%s", p.Why)
		}
		recs := Records(s)
		if full := CurrentSHA(s); full != "" && (len(recs) == 0 || recs[len(recs)-1].Result == ResultOK && recs[len(recs)-1].To != full) {
			b.WriteString("；部署进行中（已切换到新版本，部署记录在完成后写入）")
		}
		if len(recs) > 0 {
			r := recs[len(recs)-1]
			fmt.Fprintf(&b, "；最近部署 %s %s→%s %s", r.Time.Local().Format("01-02 15:04"), short(r.From), short(r.To), r.Result)
		}
		b.WriteString("\n")
	}
	return b.String()
}
