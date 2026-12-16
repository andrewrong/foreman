package deploy

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/deploy/retry"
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
	var b strings.Builder
	b.WriteString("\nkeeper 服务\n")
	for _, s := range sorted(m) {
		cur := short(CurrentSHA(s))
		if s.External() {
			cur = "外部" // no repo, no release (D-357)
		} else if cur == "" {
			cur = "未部署"
		}
		state, sick := "已停止", unavailable(s)
		switch pf, ok, _ := supervise.ReadPid(s.Dir); {
		case s.Way == "docker":
			state = supervise.DockerText(s.Dir)
		case s.IsInstall():
			state = "已安装" + s.VerifyText()
		case Spec(s).OwnerStopped():
			state = "已停止（owner）"
		case sick != "":
			state = sick
		case ok:
			switch pf.Probe() {
			case supervise.Live:
				state = "运行中"
				if retry.Pending(s) {
					state = "运行中（旧版本）" // the deploy failed before the switch (D-415)
				}
			case supervise.Unknown:
				state = "状态未知（无法确认进程）"
			}
		}
		fmt.Fprintf(&b, "  %-18s 版本 %-9s %s", s.Name, cur, state)
		b.WriteString(supervise.ProgramText(s.Dir))
		if t := LiveState(context.Background(), clock.Real(), home, s).Text(); t != "" {
			b.WriteString("；" + t)
		}
		if p, ok := readPending(s); ok && p.Manual != "" {
			fmt.Fprintf(&b, "；手动%s等待中：%s", p.Manual, p.Why)
		} else if ok {
			fmt.Fprintf(&b, "；部署等待中：%s", p.Why)
		}
		recs := Records(s)
		full := CurrentSHA(s)
		switch t := retry.Text(s); {
		case full != "" && (switchedAhead(recs, full) || retry.Switched(s, full)):
			b.WriteString("；部署中（已切换到新版本，部署记录在完成后写入）") // ahead of an older attempt's failure (D-417)
		case t != "":
			b.WriteString("；" + t)
		case full != "" && deploying(s, recs, full):
			b.WriteString("；部署中（已切换到新版本，部署记录在完成后写入）")
		}
		if len(recs) > 0 {
			r := recs[len(recs)-1]
			fmt.Fprintf(&b, "；最近部署 %s %s→%s %s", r.Time.Local().Format("01-02 15:04"), short(r.From), short(r.To), r.Result)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// deploying reports a switch to full that its record does not cover yet
// (D-215). A service without a deploy.jsonl has no deploy to speak of (D-369):
// one made before the file existed; switchTo creates it before it switches.
func deploying(s *services.Service, recs []Record, full string) bool {
	if len(recs) > 0 {
		return switchedAhead(recs, full)
	}
	_, err := os.Stat(recordPath(s))
	return err == nil
}

// unavailable is the status text of a service the keeper published as sick
// (D-326), "" when it did not: running or not, it does not do its job.
func unavailable(s *services.Service) string {
	st, ok := supervise.ReadState(s.Dir)
	if !ok {
		return ""
	}
	since := st.Since.Local().Format("01-02 15:04")
	switch st.Reason {
	case supervise.ReasonHealth:
		return fmt.Sprintf("不可用：健康检查失败（自 %s）", since)
	case supervise.ReasonStart:
		if !st.Next.IsZero() {
			return fmt.Sprintf("不可用：启动失败，下次重启 %s（自 %s）", st.Next.Local().Format("15:04"), since)
		}
		return fmt.Sprintf("不可用：启动失败（自 %s）", since)
	}
	return ""
}

// switchedAhead: the last record is a good deploy of another version than the
// current one, so a newer switch is not recorded yet.
func switchedAhead(recs []Record, full string) bool {
	if len(recs) == 0 {
		return false
	}
	r := recs[len(recs)-1]
	return r.Result == ResultOK && r.To != full
}
